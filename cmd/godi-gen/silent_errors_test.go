package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixtureCopy copies testdata/<name> into a throwaway module and returns the
// copy, for tests that write next to a fixture's sources: an interrupted run
// must not leave files in the source tree.
func fixtureCopy(t *testing.T, name string) string {
	t.Helper()
	files := make(map[string]string)
	root := filepath.Join("testdata", name)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel("testdata", path)
		if err != nil {
			return err
		}
		files[rel] = strings.ReplaceAll(string(body), "github.com/gonewx/godi/cmd/godi-gen/testdata/", "tmpmod/")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(filepath.Dir(tempPackage(t, files)), name)
}

// vetOutput writes src as the package <dir>/zz_compile_check and runs go vet on
// it, which fully type-checks it.
func vetOutput(t *testing.T, dir string, src []byte) {
	t.Helper()
	pkg := filepath.Join(dir, "zz_compile_check")
	if err := os.Mkdir(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "container_gen.go"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "vet", ".")
	cmd.Dir = pkg
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the container must compile; go vet said:\n%s", out)
	}
}

// tempPackage writes files into a throwaway module that uses this checkout of
// godi and returns the directory of its registration package "app". Nothing is
// written into the source tree. A file name may contain a subdirectory.
func tempPackage(t *testing.T, files map[string]string) string {
	t.Helper()
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	mod := t.TempDir()
	write := func(name, body string) {
		path := filepath.Join(mod, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	write("go.sum", string(sum))
	write("go.mod", fmt.Sprintf("module tmpmod\n\ngo 1.27\n\nrequire github.com/gonewx/godi v0.0.0\n\nreplace github.com/gonewx/godi => %s\n", repo))
	for name, body := range files {
		write(name, body)
	}
	return filepath.Join(mod, "app")
}

// generateTemp generates the container of a tempPackage.
func generateTemp(t *testing.T, files map[string]string) (string, error) {
	t.Helper()
	src, err := generate(tempPackage(t, files), "app", "", develVersion)
	return string(src), err
}

// runTemp generates the container beside the sources and runs the package's
// own tests against it.
func runTemp(t *testing.T, files map[string]string) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping subprocess (go test) behavior check in -short mode")
	}
	dir := tempPackage(t, files)
	out := filepath.Join(dir, "container_gen.go")
	src, err := generate(dir, "app", out, develVersion)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if err := os.WriteFile(out, src, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", ".")
	cmd.Dir = dir
	if outp, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("behavior test failed: %v\n%s", err, outp)
	}
}

func wantRejected(t *testing.T, files map[string]string, wants ...string) {
	t.Helper()
	src, err := generateTemp(t, files)
	if err == nil {
		t.Fatal("generation succeeded, want it rejected")
	}
	if src != "" {
		t.Error("a rejected generation must emit nothing")
	}
	for _, w := range wants {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error does not mention %q:\n%v", w, err)
		}
	}
}

const cacheDecls = `package app

import "github.com/gonewx/godi"

type ICache interface{ Name() string }
type Redis struct{}

func (*Redis) Name() string { return "redis" }
func NewRedis() *Redis      { return &Redis{} }

type Mem struct{}

func (*Mem) Name() string { return "mem" }
func NewMem() *Mem        { return &Mem{} }

var _ godi.Registry
`

// A marker takes effect whatever the surrounding condition says, so one written
// under control flow never means what it reads as.
func TestMarkerUnderControlFlowIsRejected(t *testing.T) {
	t.Parallel()
	bodies := map[string]string{
		"if":     "if on {\n\t\tgodi.AddSingleton[ICache, Redis](r)\n\t}",
		"else":   "if on {\n\t} else {\n\t\tgodi.AddSingleton[ICache, Redis](r)\n\t}",
		"for":    "for range 2 {\n\t\tgodi.AddSingleton[ICache, Redis](r)\n\t}",
		"range":  "for range []int{1} {\n\t\tgodi.AddSingleton[ICache, Redis](r)\n\t}",
		"switch": "switch {\n\tcase on:\n\t\tgodi.AddSingleton[ICache, Redis](r)\n\t}",
		"helper": "if on {\n\t\tAddRepo[int](r)\n\t}",
	}
	const helper = "type Repo[T any] struct{}\n\nfunc NewRepo[T any]() *Repo[T] { return &Repo[T]{} }\nfunc AddRepo[T any](r *godi.Registry) *godi.Registry {\n\treturn godi.AddSingleton[*Repo[T], Repo[T]](r)\n}\n"
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			wantRejected(t, map[string]string{
				"app/cache.go": cacheDecls,
				"app/reg.go": "package app\n\nimport \"github.com/gonewx/godi\"\n\n" + helper +
					"\nfunc register(r *godi.Registry, on bool) {\n\tgodi.AddSingleton[ICache, Mem](r)\n\t" + body + "\n}\n",
			}, "reg.go:", "control flow")
		})
	}
}

// Registrations the generator cannot read must reject generation instead of
// yielding a container that silently lacks them.
func TestUnreadableRegistrationIsRejected(t *testing.T) {
	t.Parallel()
	mods := `package mods

import "github.com/gonewx/godi"

type Clock struct{}

func NewClock() *Clock { return &Clock{} }
func Register(r *godi.Registry) { godi.AddSingleton[*Clock, Clock](r) }
func Add[T any](r *godi.Registry) {}
`
	const repo = "type Repo[T any] struct{}\n\nfunc NewRepo[T any]() *Repo[T] { return &Repo[T]{} }\n"
	cases := map[string]struct{ imports, decls, body, want string }{
		"cross-package function": {
			imports: "import \"tmpmod/mods\"\n", body: "mods.Register(r)", want: "Register"},
		"cross-package generic function": {
			imports: "import \"tmpmod/mods\"\n", body: "mods.Add[int](r)", want: "Add"},
		"cross-package function value": {
			imports: "import \"tmpmod/mods\"\n",
			body:    "for _, f := range []func(*godi.Registry){mods.Register} {\n\t\tf(r)\n\t}", want: "Register"},
		"generic method": {
			decls: repo + "type module struct{}\n\nfunc (module) AddRepo[T any](r *godi.Registry) { godi.AddSingleton[*Repo[T], Repo[T]](r) }\n",
			body:  "module{}.AddRepo[int](r)", want: "AddRepo"},
		"method of a generic type": {
			decls: repo + "type module[T any] struct{}\n\nfunc (module[T]) Add(r *godi.Registry) { godi.AddSingleton[*Repo[T], Repo[T]](r) }\n",
			body:  "module[int]{}.Add(r)", want: "Add"},
		"interface method": {
			decls: "type module interface{ Register(r *godi.Registry) }\n\nvar m module\n",
			body:  "m.Register(r)", want: "Register"},
		"marker as a value": {
			body: "for _, add := range []func(*godi.Registry) *godi.Registry{godi.AddSingleton[ICache, Redis]} {\n\t\tadd(r)\n\t}",
			want: "AddSingleton"},
		"helper as a value": {
			decls: repo + "func AddRepo[T any](r *godi.Registry) { godi.AddSingleton[*Repo[T], Repo[T]](r) }\n",
			body:  "f := AddRepo[int]\n\tf(r)", want: "AddRepo"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			wantRejected(t, map[string]string{
				"mods/mods.go": mods,
				"app/cache.go": cacheDecls,
				"app/reg.go": "package app\n\nimport \"github.com/gonewx/godi\"\n" + c.imports + "\n" + c.decls +
					"\nfunc register(r *godi.Registry) {\n\tgodi.AddSingleton[ICache, Mem](r)\n\t" + c.body + "\n}\n",
			}, "reg.go:", c.want)
		})
	}
}

// Same-package functions and methods with concrete markers are read directly,
// however they are called.
func TestReadableRegistrationFunctionsAreAccepted(t *testing.T) {
	t.Parallel()
	src, err := generateTemp(t, map[string]string{
		"app/cache.go": cacheDecls,
		"app/reg.go": `package app

import "github.com/gonewx/godi"

type module struct{}

func (module) Register(r *godi.Registry) { godi.AddSingleton[ICache, Redis](r) }
func registerMem(r *godi.Registry)       { godi.AddSingleton[ICache, Mem](r) }

func register() {
	var r godi.Registry
	module{}.Register(&r)
	for _, f := range []func(*godi.Registry){registerMem} {
		f(&r)
	}
}
`,
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	for _, w := range []string{"NewRedis()", "NewMem()"} {
		if !strings.Contains(src, w) {
			t.Errorf("container lacks %s", w)
		}
	}
}

// An alias and the type it denotes are one service type, in registrations,
// constructor parameters and implementations alike.
func TestAliasIsTheSameServiceType(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/cache.go": cacheDecls,
		"app/reg.go": `package app

import "github.com/gonewx/godi"

type CacheAlias = ICache
type MemAlias = Mem

type Box[T any] struct{}

func NewBox[T any]() *Box[T] { return &Box[T]{} }

type User struct {
	one ICache
	all []ICache
	box *Box[ICache]
}

func NewUser(one ICache, all []ICache, box *Box[ICache]) *User { return &User{one, all, box} }

func register() {
	var r godi.Registry
	godi.AddSingleton[ICache, Redis](&r)
	godi.AddSingleton[CacheAlias, MemAlias](&r)
	godi.AddSingleton[*Box[CacheAlias], Box[CacheAlias]](&r)
	godi.AddSingleton[*User, User](&r)
}
`,
		"app/app_test.go": `package app

import (
	"testing"

	"github.com/gonewx/godi"
)

func TestAlias(t *testing.T) {
	t.Parallel()
	root, err := NewRoot()
	if err != nil {
		t.Fatal(err)
	}
	if got := godi.GetRequired[ICache](root).Name(); got != "mem" {
		t.Errorf("GetRequired = %s, want the last registration, mem", got)
	}
	if n := len(godi.GetServices[ICache](root)); n != 2 {
		t.Errorf("GetServices returned %d services, want 2", n)
	}
	u := godi.GetRequired[*User](root)
	if u.one.Name() != "mem" || len(u.all) != 2 || u.box == nil {
		t.Errorf("injected %s and %d services, want mem and 2", u.one.Name(), len(u.all))
	}
}
`,
	})
}

// Accessors numbered by source position must not be exported when a shift would
// silently return another instance of the same type; differently typed
// duplicates keep theirs, since a shift there no longer compiles.
func TestNumberedAccessorsOfOneTypeAreNotExported(t *testing.T) {
	t.Parallel()
	src, err := generateTemp(t, map[string]string{
		"a/a.go": "package a\n\ntype Impl struct{}\n\nfunc New" + "Impl() *Impl { return &Impl{} }\n",
		"b/b.go": "package b\n\ntype Impl struct{}\n\nfunc New" + "Impl() *Impl { return &Impl{} }\n",
		"app/reg.go": `package app

import (
	"github.com/gonewx/godi"
	"tmpmod/a"
	"tmpmod/b"
)

type Endpoint struct{ Path string }
type Job struct{ Name string }

func register() {
	var r godi.Registry
	godi.AddSingletonFactory[*Endpoint](&r, func(godi.Provider) *Endpoint { return &Endpoint{"/login"} })
	godi.AddSingletonFactory[*Endpoint](&r, func(godi.Provider) *Endpoint { return &Endpoint{"/logout"} })
	godi.AddTransientFactory[*Job](&r, func(godi.Provider) *Job { return &Job{"a"} })
	godi.AddTransientFactory[*Job](&r, func(godi.Provider) *Job { return &Job{"b"} })
	godi.AddSingleton[*a.Impl, a.Impl](&r)
	godi.AddSingleton[*b.Impl, b.Impl](&r)
}
`,
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	for _, unwanted := range []string{") Ptr_Endpoint() ", ") Ptr_Endpoint__2() ", ") NewPtr_Job() ", ") NewPtr_Job__2() "} {
		if strings.Contains(src, unwanted) {
			t.Errorf("container exports position-dependent accessor%s", unwanted)
		}
	}
	for _, w := range []string{") Impl() *a.Impl", ") Impl__2() *b.Impl"} {
		if !strings.Contains(src, w) {
			t.Errorf("container lacks accessor %q", w)
		}
	}
}

// A factory is inlined into a method of the container, so a name that would
// mean something else there must be rejected.
func TestFactoryNameBoundElsewhereIsRejected(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ decls, params, factory, want string }{
		"package variable shadowed by the receiver": {
			decls: "var r any = 1\n", factory: "&Box{r}", want: "receiver"},
		"captured parameter with a package-level namesake": {
			decls: "var cfg any = 1\n", params: "cfg any", factory: "&Box{cfg}", want: "cfg"},
		"captured map key": {
			decls: "var cfg = \"x\"\n", params: "cfg string", factory: "&Box{map[string]int{cfg: 1}}", want: "cfg"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			wantRejected(t, map[string]string{
				"app/reg.go": "package app\n\nimport \"github.com/gonewx/godi\"\n\ntype Box struct{ v any }\n\n" + c.decls +
					"\nfunc register(" + c.params + ") {\n\tvar reg godi.Registry\n\tgodi.AddSingletonFactory[*Box](&reg, func(p godi.Provider) *Box { return " + c.factory + " })\n}\n",
			}, "reg.go:", c.want)
		})
	}
}

// Names the factory declares itself, and struct fields, are free to be anything.
func TestFactoryOwnNamesAreAccepted(t *testing.T) {
	t.Parallel()
	_, err := generateTemp(t, map[string]string{
		"app/reg.go": `package app

import "github.com/gonewx/godi"

type Box struct{ r any }

func register() {
	var reg godi.Registry
	godi.AddSingletonFactory[*Box](&reg, func(r godi.Provider) *Box {
		s := &Box{r: 1}
		switch x := s.r.(type) {
		case int:
			_ = x
		}
		return s
	})
}
`,
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
}

// New{Impl} of a closed generic implementation need not be generic itself.
func TestGenericImplWithNonGenericConstructor(t *testing.T) {
	t.Parallel()
	src, err := generateTemp(t, map[string]string{
		"app/reg.go": `package app

import "github.com/gonewx/godi"

type User struct{}
type Repo[T any] struct{}

func NewRepo() *Repo[User] { return &Repo[User]{} }

func register() {
	var r godi.Registry
	godi.AddSingleton[*Repo[User], Repo[User]](&r)
}
`,
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if !strings.Contains(src, "v := NewRepo()") {
		t.Error("container does not call the non-generic constructor")
	}
}

func TestGenericConstructorArityMismatchIsRejected(t *testing.T) {
	t.Parallel()
	wantRejected(t, map[string]string{
		"app/reg.go": `package app

import "github.com/gonewx/godi"

type User struct{}
type Repo[T any] struct{}

func NewRepo[T, U any]() *Repo[T] { return &Repo[T]{} }

func register() {
	var r godi.Registry
	godi.AddSingleton[*Repo[User], Repo[User]](&r)
}
`,
	}, "NewRepo", "type parameter")
}

// A failed NewRoot names the service whose construction failed, not the one
// that asked for it, and keeps the cause.
func TestNewRootErrorNamesFailingService(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": `package app

import (
	"errors"

	"github.com/gonewx/godi"
)

var (
	errRefused = errors.New("connection refused")
	nilDeref   bool
)

type DB struct{ n int }

func NewDB() (*DB, error) {
	if nilDeref {
		var d *DB
		d.n = 1
	}
	return nil, errRefused
}

type Repo struct{}

func NewRepo(*DB) *Repo { return &Repo{} }


func register() {
	var r godi.Registry
	godi.AddSingleton[*Repo, Repo](&r)
	godi.AddSingleton[*DB, DB](&r)
}
`,
		"app/app_test.go": `package app

import (
	"errors"
	"strings"
	"testing"
)

func TestName(t *testing.T) {
	t.Parallel()
	_, err := NewRoot()
	if !errors.Is(err, errRefused) || !strings.Contains(err.Error(), "DB") || strings.Contains(err.Error(), "Repo") {
		t.Errorf("NewRoot error = %v, want one naming DB and wrapping the cause", err)
	}
	nilDeref = true
	if _, err = NewRoot(); err == nil || !strings.Contains(err.Error(), "DB") {
		t.Errorf("NewRoot error = %v, want one naming DB", err)
	}
}
`,
	})
}

// A dependency failure that a factory recovered from is not blamed for a later one.
func TestNewRootErrorIgnoresToleratedFailure(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": `package app

import (
	"errors"

	"github.com/gonewx/godi"
)

type Optional struct{}

func NewOptional() (*Optional, error) { return nil, errors.New("optional is down") }

type Tolerant struct{}

func newTolerant(p godi.Provider) *Tolerant {
	defer func() { _ = recover() }()
	godi.GetRequired[*Optional](p)
	return &Tolerant{}
}

func tolerant(p godi.Provider) *Tolerant {
	newTolerant(p)
	return &Tolerant{}
}

type Broken struct{}

func NewBroken() (*Broken, error) { return nil, errors.New("broken") }

func register() {
	var r godi.Registry
	godi.AddSingletonFactory[*Tolerant](&r, tolerant)
	godi.AddSingleton[*Broken, Broken](&r)
	godi.AddSingleton[*Optional, Optional](&r)
}
`,
		"app/app_test.go": `package app

import (
	"strings"
	"testing"
)

func TestBlame(t *testing.T) {
	t.Parallel()
	_, err := NewRoot()
	if err == nil || !strings.Contains(err.Error(), "constructing Broken: broken") {
		t.Errorf("NewRoot error = %v, want one naming Broken", err)
	}
}
`,
	})
}

// Every exported way to resolve rejects a closed container.
func TestAccessorsRejectClosedContainer(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": `package app

import "github.com/gonewx/godi"

type Store struct{}

func NewStore() *Store { return &Store{} }

type Tmp struct{}

func NewTmp() *Tmp { return &Tmp{} }

type Conn struct{}

func NewConn() (*Conn, error) { return &Conn{}, nil }

func register() {
	var r godi.Registry
	godi.AddSingleton[*Store, Store](&r)
	godi.AddTransient[*Tmp, Tmp](&r)
	godi.AddTransient[*Conn, Conn](&r)
	godi.AddTransientFactory[any](&r, func(godi.Provider) any { return 1 })
}
`,
		"app/app_test.go": `package app

import (
	"errors"
	"testing"

	"github.com/gonewx/godi"
)

func TestClosed(t *testing.T) {
	t.Parallel()
	root, err := NewRoot()
	if err != nil {
		t.Fatal(err)
	}
	open := root.CreateScope().(*RootScope)
	closed := root.CreateScope().(*RootScope)
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	check := func(name string, wantPanic bool, f func()) {
		t.Helper()
		defer func() {
			err, _ := recover().(error)
			if errors.Is(err, godi.ErrProviderClosed) != wantPanic {
				t.Errorf("%s: recovered %v, want ErrProviderClosed: %v", name, err, wantPanic)
			}
		}()
		f()
	}
	all := func(prefix string, wantPanic bool) {
		t.Helper()
		check(prefix+"root.Store", wantPanic, func() { root.Store() })
		check(prefix+"root.NewTmp", wantPanic, func() { root.NewTmp() })
		check(prefix+"root.NewConn", wantPanic, func() { _, _ = root.NewConn() })
		check(prefix+"root.Newany", wantPanic, func() { root.Newany() })
		check(prefix+"scope.Store", wantPanic, func() { open.Store() })
		check(prefix+"scope.NewTmp", wantPanic, func() { open.NewTmp() })
	}
	all("open: ", false)
	check("closed scope.Store", true, func() { closed.Store() })
	check("closed scope.NewTmp", true, func() { closed.NewTmp() })
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	all("closed: ", true)
}
`,
	})
}

// The closed guard also covers a container that holds nothing but singletons.
func TestSingletonOnlyAccessorRejectsClosedContainer(t *testing.T) {
	t.Parallel()
	src, err := generateTemp(t, map[string]string{
		"app/cache.go": cacheDecls,
		"app/reg.go":   "package app\n\nimport \"github.com/gonewx/godi\"\n\nfunc register(r *godi.Registry) { godi.AddSingleton[ICache, Mem](r) }\n",
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if body := emittedFunc(t, src, "func (r *Root) Mem() ICache {"); !strings.Contains(body, "ProviderClosedError") {
		t.Errorf("Mem() has no closed guard:\n%s", body)
	}
}
