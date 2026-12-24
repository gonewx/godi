package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// regFile is a registration file of package app with body in register.
func regFile(decls, body string) string {
	return "package app\n\nimport \"github.com/gonewx/godi\"\n\n" + decls +
		"\nfunc register(r *godi.Registry) {\n" + body + "\n}\n"
}

// testFile is a test file of package app; root is a fresh container.
func testFile(body string) string {
	return "package app\n\nimport \"testing\"\n\nfunc TestContainer(t *testing.T) {\n" +
		"\troot, err := NewRoot()\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n" + body + "\n}\n"
}

func TestVariadicConstructorParameter(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": regFile(`
type Option interface{ Value() int }
type One struct{}
func NewOne() *One { return &One{} }
func (*One) Value() int { return 1 }
type Two struct{}
func NewTwo() *Two { return &Two{} }
func (*Two) Value() int { return 2 }

type Server struct{ dep *Dep; sum, n int }
type Dep struct{}
func NewDep() *Dep { return &Dep{} }
func NewServer(d *Dep, opts ...Option) (*Server, error) {
	s := &Server{dep: d, n: len(opts)}
	for _, o := range opts { s.sum += o.Value() }
	return s, nil
}

type Bare struct{ n int }
func NewBare(extra ...string) *Bare { return &Bare{n: len(extra)} }
type Scoped struct{ n int }
func NewScoped(opts ...Option) *Scoped { return &Scoped{n: len(opts)} }
type Fresh struct{ n int }
func NewFresh(opts ...Option) *Fresh { return &Fresh{n: len(opts)} }
`, `
	godi.AddSingleton[Option, One](r)
	godi.AddSingleton[Option, Two](r)
	godi.AddSingleton[*Dep, Dep](r)
	godi.AddSingleton[*Server, Server](r)
	godi.AddSingleton[*Bare, Bare](r)
	godi.AddScoped[*Scoped, Scoped](r)
	godi.AddTransient[*Fresh, Fresh](r)`),
		"app/reg_test.go": testFile(`
	if s := root.Server(); s.n != 2 || s.sum != 3 || s.dep == nil {
		t.Errorf("Server = %+v, want both options", s)
	}
	if b := root.Bare(); b.n != 0 {
		t.Errorf("Bare = %+v, want no extras", b)
	}
	if s := root.Scoped(); s.n != 2 {
		t.Errorf("Scoped = %+v", s)
	}
	if f := root.NewFresh(); f.n != 2 {
		t.Errorf("Fresh = %+v", f)
	}`),
	})
}

// A slice of an interface nobody registered is an empty list, as in dotnet. A
// slice of anything else is far more likely a forgotten registration.
func TestCollectionWithoutRegistrations(t *testing.T) {
	t.Parallel()
	t.Run("interface", func(t *testing.T) {
		t.Parallel()
		runTemp(t, map[string]string{
			"plug/plug.go": "package plug\n\ntype IPlugin interface{ Run() }\n",
			"app/reg.go": strings.Replace(regFile(`
type Host struct{ n int }
func NewHost(ps []plug.IPlugin) *Host { return &Host{n: len(ps)} }
`, "\tgodi.AddSingleton[*Host, Host](r)"), "import \"github.com/gonewx/godi\"", "import (\n\t\"github.com/gonewx/godi\"\n\t\"tmpmod/plug\"\n)", 1),
			"app/reg_test.go": testFile("\tif root.Host().n != 0 {\n\t\tt.Error(\"want an empty list\")\n\t}"),
		})
	})
	for _, elem := range []string{"string", "*Plugin"} {
		t.Run(elem, func(t *testing.T) {
			t.Parallel()
			wantRejected(t, map[string]string{"app/reg.go": regFile(`
type Plugin struct{}
type Host struct{}
func NewHost(ps []`+elem+`) *Host { return &Host{} }
`, "\tgodi.AddSingleton[*Host, Host](r)")}, "missing dependency", "Host")
		})
	}
}

// The registration of a type itself answers for that type, whatever other
// registrations share its implementation and in whatever order.
func TestSameImplementationUnderTwoTypes(t *testing.T) {
	t.Parallel()
	decls := `
type IFoo interface{ ID() int }
type Foo struct{ id int }
var made int
func NewFoo() *Foo { made++; return &Foo{id: made} }
func (f *Foo) ID() int { return f.id }
type User struct{ foo *Foo; ifoo IFoo }
func NewUser(f *Foo, i IFoo) *User { return &User{f, i} }
`
	for name, regs := range map[string]string{
		"pointer first":   "\tgodi.AddSingleton[*Foo, Foo](r)\n\tgodi.AddSingleton[IFoo, Foo](r)",
		"interface first": "\tgodi.AddSingleton[IFoo, Foo](r)\n\tgodi.AddSingleton[*Foo, Foo](r)",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runTemp(t, map[string]string{
				"app/reg.go": regFile(decls, regs+"\n\tgodi.AddSingleton[*User, User](r)"),
				"app/reg_test.go": testFile(`
	u := root.User()
	if want, _ := root.Get[*Foo](); u.foo != want {
		t.Error("User did not get the *Foo registration")
	}
	if want, _ := root.Get[IFoo](); u.ifoo != want {
		t.Error("User did not get the IFoo registration")
	}`),
			})
		})
	}
}

func TestUnexportedConstructor(t *testing.T) {
	t.Parallel()
	t.Run("accepted", func(t *testing.T) {
		t.Parallel()
		runTemp(t, map[string]string{
			"app/reg.go": regFile(`
type IFoo interface{ Foo() string }
type foo struct{}
func newFoo() *foo { return &foo{} }
func (*foo) Foo() string { return "newFoo" }

type bar struct{ via string }
func newBar() *bar { return &bar{"newBar"} }
func Newbar() *bar { return &bar{"Newbar"} }

type Box[T any] struct{ v T }
func newBox[T any]() *Box[T] { return &Box[T]{} }
`, `
	godi.AddSingleton[IFoo, foo](r)
	godi.AddSingleton[*bar, bar](r)
	godi.AddSingleton[*Box[int], Box[int]](r)`),
			"app/reg_test.go": testFile(`
	if v, _ := root.Get[IFoo](); v.Foo() != "newFoo" {
		t.Error("wrong foo")
	}
	if v, _ := root.Get[*bar](); v.via != "Newbar" {
		t.Error("New{Impl} must keep its precedence")
	}
	if _, ok := root.Get[*Box[int]](); !ok {
		t.Error("no Box[int]")
	}`),
		})
	})
	// newFoo is the constructor of Foo here, not of foo.
	t.Run("of another type", func(t *testing.T) {
		t.Parallel()
		wantRejected(t, map[string]string{"app/reg.go": regFile(`
type IFoo interface{ F() }
type foo struct{}
func (foo) F() {}
type Foo struct{}
func (Foo) F() {}
func newFoo() *Foo { return &Foo{} }
`, "\tgodi.AddSingleton[IFoo, foo](r)")}, "newFoo", "*Foo", "Newfoo")
	})
	t.Run("from another package", func(t *testing.T) {
		t.Parallel()
		dir := tempPackage(t, map[string]string{"app/reg.go": regFile(`
type Foo struct{}
func newFoo() *Foo { return &Foo{} }
`, "\tgodi.AddSingleton[*Foo, Foo](r)")})
		_, err := generate(dir, "container", "", develVersion)
		if err == nil || !strings.Contains(err.Error(), "newFoo") || !strings.Contains(err.Error(), "unexported") {
			t.Errorf("error does not say that newFoo is unexported: %v", err)
		}
	})
}

func TestKeysThatUsedToCollide(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("k", 100)
	runTemp(t, map[string]string{
		"app/reg.go": regFile(`
type DB struct{ name string }
`, fmt.Sprintf(`
	godi.AddKeyedSingletonFactory[*DB](r, %[1]q, func(godi.Provider) *DB { return &DB{"a"} })
	godi.AddKeyedSingletonFactory[*DB](r, %[2]q, func(godi.Provider) *DB { return &DB{"b"} })
	godi.AddKeyedTransientFactory[*DB](r, "主库", func(godi.Provider) *DB { return &DB{"主"} })
	godi.AddKeyedTransientFactory[*DB](r, "从库", func(godi.Provider) *DB { return &DB{"从"} })`, long+"a", long+"b")),
		"app/reg_test.go": strings.Replace(testFile(fmt.Sprintf(`
	for key, want := range map[string]string{%q: "a", %q: "b", "主库": "主", "从库": "从"} {
		if got := godi.GetRequiredKeyed[*DB](root, key).name; got != want {
			t.Errorf("key %%q = %%q, want %%q", key, got, want)
		}
	}`, long+"a", long+"b")), "import \"testing\"", "import (\n\t\"testing\"\n\n\t\"github.com/gonewx/godi\"\n)", 1),
	})
}

// The container type can be renamed when the package already has a Root.
func TestRootName(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"app/reg.go": regFile(`
type Root struct{ v int }
type RootScope struct{}
func NewRoot() *Root { return &Root{v: 5} }
var _ RootScope
type Dep struct{}
func NewDep() *Dep { return &Dep{} }
`, "\tgodi.AddSingleton[*Root, Root](r)\n\tgodi.AddScoped[*Dep, Dep](r)\n\tgodi.AddTransientFactory[int](r, func(p godi.Provider) int { return NewRoot().v })"),
		"app/reg_test.go": `package app

import (
	"testing"

	"github.com/gonewx/godi"
)

func TestContainer(t *testing.T) {
	var c *AppContainer
	c, err := NewAppContainer()
	if err != nil {
		t.Fatal(err)
	}
	if c.Root().v != 5 {
		t.Error("the user's Root is not the registered one")
	}
	s := c.CreateScope()
	if _, ok := godi.Get[*Dep](s); !ok {
		t.Error("no Dep")
	}
	if v, _ := godi.Get[int](s); v != 5 {
		t.Error("the factory did not call the user's NewRoot")
	}
}
`,
	}
	t.Run("default name is taken", func(t *testing.T) {
		t.Parallel()
		wantRejected(t, files, "reg.go:", "Root", "-root")
	})
	t.Run("renamed", func(t *testing.T) {
		t.Parallel()
		if testing.Short() {
			t.Skip("runs go test")
		}
		dir := tempPackage(t, files)
		bin := filepath.Join(t.TempDir(), "godi-gen")
		if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		// Twice: the second run sees its own product.
		for range 2 {
			cmd := exec.Command(bin, "-pkg", "app", "-root", "AppContainer", "-out", "container_gen.go", ".")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		}
		cmd := exec.Command("go", "test", "-count=1", ".")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, bad := range []string{"container", "App Container", "func", ""} {
			cmd := exec.Command(bin, "-pkg", "app", "-root", bad, ".")
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "-root") {
				t.Errorf("-root %q accepted: %s", bad, out)
			}
		}
	})
}

// manyServices registers n singletons S0…S<n-1>, plus one of each other kind.
func manyServices(n int) (decls, body string) {
	var d, b strings.Builder
	for i := range n {
		fmt.Fprintf(&d, "type S%d struct{ n int }\nfunc NewS%d() *S%d { return &S%d{%d} }\n", i, i, i, i, i)
		fmt.Fprintf(&b, "\tgodi.AddSingleton[*S%d, S%d](r)\n", i, i)
	}
	d.WriteString("type Sc struct{ n int }\nfunc NewSc() *Sc { return &Sc{1} }\ntype Tr struct{ n int }\nfunc NewTr() *Tr { return &Tr{1} }\n")
	b.WriteString("\tgodi.AddScoped[*Sc, Sc](r)\n\tgodi.AddTransient[*Tr, Tr](r)\n\tgodi.AddKeyedSingleton[*Tr, Tr](r, \"k\")\n\tgodi.AddKeyedSingleton[*Sc, Sc](r, \"k\")\n")
	return d.String(), b.String()
}

// Containers with many services look types up instead of comparing them one by
// one; what they resolve must not change.
func TestManyServices(t *testing.T) {
	t.Parallel()
	decls, body := manyServices(40)
	runTemp(t, map[string]string{
		"app/reg.go": regFile(decls, body),
		"app/reg_test.go": `package app

import (
	"testing"

	"github.com/gonewx/godi"
)

func TestContainer(t *testing.T) {
	root, err := NewRoot()
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]godi.Provider{"root": root, "scope": root.CreateScope()} {
		if v, ok := godi.Get[*S0](p); !ok || v.n != 0 {
			t.Error(name, "S0", v, ok)
		}
		if v, ok := godi.Get[*S39](p); !ok || v.n != 39 {
			t.Error(name, "S39", v, ok)
		}
		if v := godi.GetServices[*S20](p); len(v) != 1 || v[0].n != 20 {
			t.Error(name, "S20", v)
		}
		if _, ok := godi.Get[*Sc](p); !ok || godi.GetRequired[*Sc](p) != godi.GetRequired[*Sc](p) {
			t.Error(name, "Sc")
		}
		if godi.GetRequired[*Tr](p) == godi.GetRequired[*Tr](p) {
			t.Error(name, "Tr")
		}
		if _, ok := godi.GetKeyed[*Tr](p, "k"); !ok {
			t.Error(name, "keyed Tr")
		}
		if _, ok := godi.GetKeyed[*S1](p, "k"); ok {
			t.Error(name, "S1 has no key")
		}
		if v := p.GetKeyedServices(typeOf[*Tr](), godi.AnyKey); len(v) != 1 {
			t.Error(name, "AnyKey", v)
		}
		if _, ok := godi.Get[string](p); ok || p.IsService(typeOf[string]()) || p.IsKeyedService(typeOf[string](), "k") {
			t.Error(name, "string is not registered")
		}
		if !p.IsService(typeOf[*S39]()) || !p.IsKeyedService(typeOf[*Sc](), "k") {
			t.Error(name, "IsService")
		}
	}
}
`,
		"app/typeof_test.go": "package app\n\nimport \"reflect\"\n\nfunc typeOf[T any]() reflect.Type { return reflect.TypeFor[T]() }\n",
	})
}

func TestLargeContainerUsesTypeIndex(t *testing.T) {
	t.Parallel()
	for n, want := range map[int]bool{3: false, 40: true} {
		decls, body := manyServices(n)
		src, err := generateTemp(t, map[string]string{"app/reg.go": regFile(decls, body)})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(src, "map[reflect.Type]int{"); got != want {
			t.Errorf("%d services: type index emitted = %v, want %v", n, got, want)
		}
	}
}

// A singleton that only implements AsyncDisposable is released when NewRoot
// fails after building it.
func TestNewRootFailureReleasesAsyncOnlySingleton(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": strings.Replace(regFile(`
var closed int
type Conn struct{}
func NewConn() *Conn { return &Conn{} }
func (*Conn) CloseAsync(context.Context) error { closed++; return nil }
type Bad struct{}
func NewBad(*Conn) (*Bad, error) { return nil, errors.New("bad") }
`, "\tgodi.AddSingleton[*Conn, Conn](r)\n\tgodi.AddSingleton[*Bad, Bad](r)"),
			"import \"github.com/gonewx/godi\"", "import (\n\t\"context\"\n\t\"errors\"\n\n\t\"github.com/gonewx/godi\"\n)", 1),
		"app/reg_test.go": `package app

import "testing"

func TestContainer(t *testing.T) {
	if _, err := NewRoot(); err == nil || closed != 1 {
		t.Errorf("err = %v, closed = %d; want an error and one release", err, closed)
	}
}
`,
	})
}

// The generated-code marker is not the package's documentation, and the
// emitted comments mean something to a reader without this repository.
func TestGeneratedFileReadsAsUserCode(t *testing.T) {
	t.Parallel()
	dir := tempPackage(t, map[string]string{"app/reg.go": regFile("type A struct{}\nfunc NewA() *A { return &A{} }\n", "\tgodi.AddSingleton[*A, A](r)")})
	out := filepath.Join(dir, "container_gen.go")
	src, err := generate(dir, "app", out, develVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, src, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "doc", ".")
	cmd.Dir = dir
	doc, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, doc)
	}
	if strings.Contains(string(doc), "Code generated") {
		t.Errorf("go doc shows the generated-code marker:\n%s", doc)
	}
	if strings.Contains(string(src), "AD-") {
		t.Errorf("emitted code refers to internal decision numbers:\n%s", src)
	}
}
