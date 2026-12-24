package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// inputTestFile is a test file of package app whose container takes inputs.
func inputTestFile(imports, body string) string {
	return "package app\n\nimport (\n\t\"testing\"\n" + imports + ")\n\nfunc TestContainer(t *testing.T) {\n" + body + "\n}\n"
}

func TestInputIsAParameterOfNewRoot(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": regFile(`
type ServerConfig struct{ url string }
type Store struct{ url string }
func NewStore(c *ServerConfig) *Store { return &Store{url: c.url} }
type Session struct{ cfg *ServerConfig }
func NewSession(c *ServerConfig) *Session { return &Session{cfg: c} }
type View struct{ limit int }
type Limit int
`, `
	godi.AddSingleton[*Store, Store](r)
	godi.AddInput[*ServerConfig](r)
	godi.AddInput[Limit](r)
	godi.AddScoped[*Session, Session](r)
	godi.AddTransientFactory[*View](r, func(p godi.Provider) *View {
		return &View{limit: int(godi.GetRequired[Limit](p))}
	})`),
		"app/reg_test.go": inputTestFile("\t\"github.com/gonewx/godi\"\n", `
	cfg := &ServerConfig{url: "db"}
	var build func(*ServerConfig, Limit) (*Root, error) = NewRoot
	root, err := build(cfg, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got := root.Store().url; got != "db" {
		t.Errorf("Store.url = %q", got)
	}
	if godi.GetRequired[*ServerConfig](root) != cfg {
		t.Error("Get does not return the input")
	}
	if all := godi.GetServices[*ServerConfig](root); len(all) != 1 || all[0] != cfg {
		t.Errorf("GetServices = %v", all)
	}
	sc := root.CreateScope()
	if godi.GetRequired[*Session](sc).cfg != cfg || godi.GetRequired[*ServerConfig](sc) != cfg {
		t.Error("the scope does not see the input")
	}
	if got := godi.GetRequired[*View](sc).limit; got != 7 {
		t.Errorf("limit = %d", got)
	}`),
	})
}

// The caller owns an input: neither Close nor a failed build releases it.
func TestInputIsNotClosed(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": regFile(`
type Conn struct{ closed int }
func (c *Conn) Close() error { c.closed++; return nil }
type Owned struct{ closed *int }
func (o *Owned) Close() error { *o.closed++; return nil }
var ownedClosed int
var fail bool
func NewOwned(c *Conn) (*Owned, error) { return &Owned{closed: &ownedClosed}, nil }
type Last struct{}
func NewLast(o *Owned) *Last { if fail { panic("no") }; return &Last{} }
`, `
	godi.AddInput[*Conn](r)
	godi.AddSingleton[*Owned, Owned](r)
	godi.AddSingleton[*Last, Last](r)`),
		"app/reg_test.go": inputTestFile("", `
	c := &Conn{}
	root, err := NewRoot(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if c.closed != 0 || ownedClosed != 1 {
		t.Errorf("after Close: input closed %d times, singleton %d", c.closed, ownedClosed)
	}
	fail = true
	if _, err := NewRoot(c); err == nil {
		t.Fatal("NewRoot succeeded")
	}
	if c.closed != 0 || ownedClosed != 2 {
		t.Errorf("after a failed build: input closed %d times, singleton %d", c.closed, ownedClosed)
	}`),
	})
}

// A form B factory that returns an input makes it a factory product, which the
// container closes (README, Known Limitations).
func TestInputReturnedByAFactoryIsClosed(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": regFile(`
type Conn struct{ closed int }
func (c *Conn) Close() error { c.closed++; return nil }
type Querier interface{ Close() error }
`, `
	godi.AddInput[*Conn](r)
	godi.AddSingletonFactory[Querier](r, func(p godi.Provider) Querier { return godi.GetRequired[*Conn](p) })`),
		"app/reg_test.go": inputTestFile("", `
	c := &Conn{}
	root, err := NewRoot(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Close(); err != nil || c.closed != 1 {
		t.Errorf("closed %d times, error %v", c.closed, err)
	}`),
	})
}

func TestNilInputIsAnError(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": regFile(`
type Clock interface{ Now() int }
type fixed struct{}
func (fixed) Now() int { return 1 }
type Config struct{}
type Hook func()
var built int
type Early struct{}
func NewEarly() *Early { built++; return &Early{} }
`, `
	godi.AddSingleton[*Early, Early](r)
	godi.AddInput[*Config](r)
	godi.AddInput[Clock](r)
	godi.AddInput[Hook](r)
	godi.AddInput[chan int](r)
	godi.AddInput[[]string](r)
	godi.AddInput[map[string]int](r)`),
		"app/reg_test.go": inputTestFile("\t\"errors\"\n\t\"strings\"\n\t\"github.com/gonewx/godi\"\n", `
	cfg, clock, hook, ch := &Config{}, Clock(fixed{}), Hook(func() {}), make(chan int)
	for want, build := range map[string]func() (*Root, error){
		"*Config":  func() (*Root, error) { return NewRoot(nil, clock, hook, ch, nil, nil) },
		"Clock":    func() (*Root, error) { return NewRoot(cfg, nil, hook, ch, nil, nil) },
		"Hook":     func() (*Root, error) { return NewRoot(cfg, clock, nil, ch, nil, nil) },
		"chan int": func() (*Root, error) { return NewRoot(cfg, clock, hook, nil, nil, nil) },
	} {
		root, err := build()
		if root != nil || !errors.Is(err, godi.ErrNilInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("nil %s: root %v, error %v", want, root, err)
		}
	}
	if built != 0 {
		t.Errorf("%d singletons were built before the nil input was reported", built)
	}
	root, err := NewRoot(cfg, clock, hook, ch, nil, nil)
	if err != nil {
		t.Fatalf("nil slice and map are empty collections: %v", err)
	}
	if v, ok := godi.Get[[]string](root); !ok || len(v) != 0 {
		t.Errorf("nil slice resolves as %v, %v", v, ok)
	}`),
	})
}

// Among several registrations of one type an input takes part like any other:
// the last one wins and GetServices lists all.
func TestInputAmongOtherRegistrations(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": regFile(`
type Named interface{ Name() string }
type Given string
func (g Given) Name() string { return string(g) }
type Built struct{}
func NewBuilt() *Built { return &Built{} }
func (*Built) Name() string { return "built" }
`, `
	godi.AddInput[Named](r)
	godi.AddSingleton[Named, Built](r)`),
		"app/reg_test.go": inputTestFile("\t\"github.com/gonewx/godi\"\n", `
	root, err := NewRoot(Given("given"))
	if err != nil {
		t.Fatal(err)
	}
	all := godi.GetServices[Named](root)
	if len(all) != 2 || all[0].Name() != "given" || all[1].Name() != "built" {
		t.Errorf("GetServices = %v", all)
	}
	if got := godi.GetRequired[Named](root).Name(); got != "built" {
		t.Errorf("GetRequired = %q, want the last registration", got)
	}`),
	})
}

// A parameter name must not be a keyword, hide what the body of NewRoot uses,
// or repeat.
func TestInputParameterNames(t *testing.T) {
	t.Parallel()
	src, err := generateTemp(t, map[string]string{
		"other/other.go": "package other\n\ntype Config struct{}\n",
		"app/reg.go": `package app

import (
	"github.com/gonewx/godi"
	"tmpmod/other"
)

type (
	Func    struct{}
	Nil     struct{}
	R       struct{}
	Err     struct{}
	Runtime struct{}
	Godi    struct{}
	Recover struct{}
	Config  struct{}
	HTTPClient struct{}
	DB struct{}
)

type Closer struct{}

func NewCloser() *Closer { return &Closer{} }
func (*Closer) Close() error { return nil }

func register(r *godi.Registry) {
	godi.AddInput[*Func](r)
	godi.AddInput[*Nil](r)
	godi.AddInput[*R](r)
	godi.AddInput[*Err](r)
	godi.AddInput[*Runtime](r)
	godi.AddInput[*Godi](r)
	godi.AddInput[*Recover](r)
	godi.AddInput[*Config](r)
	godi.AddInput[*other.Config](r)
	godi.AddInput[*HTTPClient](r)
	godi.AddInput[DB](r)
	godi.AddSingleton[*Closer, Closer](r)
}
`})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"httpClient *HTTPClient", "db DB", "config *Config"} {
		if !strings.Contains(src, want) {
			t.Errorf("no parameter %q in:\n%s", want, src)
		}
	}
}

func TestInputDeclaredTwiceIsRejected(t *testing.T) {
	t.Parallel()
	wantRejected(t, map[string]string{"app/reg.go": regFile(`
type Config struct{}
type Alias = Config
`, `
	godi.AddInput[*Config](r)
	godi.AddInput[*Alias](r)`)}, "reg.go:12", "reg.go:11", "*Alias", "AddInput")
}

func TestInputInControlFlowIsRejected(t *testing.T) {
	t.Parallel()
	wantRejected(t, map[string]string{"app/reg.go": regFile(`
type Config struct{}
`, `
	if true {
		godi.AddInput[*Config](r)
	}`)}, "AddInput", "if")
}

// The container may live in another package than the registrations.
func TestInputInAnotherPackageWithRootName(t *testing.T) {
	t.Parallel()
	dir := tempPackage(t, map[string]string{"app/reg.go": regFile(`
type Scope struct{}
type User struct{}
func NewUser(s *Scope) *User { return &User{} }
`, `
	godi.AddInput[*Scope](r)
	godi.AddSingleton[*User, User](r)`)})
	src, err := generateNamed(dir, "container", "", develVersion, "AppContainer")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "func NewAppContainer(scope *app.Scope) (root *AppContainer, err error)") {
		t.Errorf("unexpected signature in:\n%s", src)
	}
	vetOutput(t, dir, src)
}

// Adding an input changes NewRoot's signature. The callers in the registration
// package are updated before the container is, so the previous container must
// not stop the generator, whichever way the signature changes.
func TestInputAddedOrRemovedWithAStaleContainer(t *testing.T) {
	t.Parallel()
	const decls = "\ntype Config struct{}\ntype A struct{}\nfunc NewA() *A { return &A{} }\n"
	const without = "\tgodi.AddSingleton[*A, A](r)"
	const with = without + "\n\tgodi.AddInput[*Config](r)"
	use := func(args string) string {
		return "package app\n\nfunc Start() error {\n\troot, err := NewRoot(" + args + ")\n\tif err != nil {\n\t\treturn err\n\t}\n\treturn root.Close()\n}\n"
	}
	for name, c := range map[string]struct{ before, after, use string }{
		"added":   {without, with, use("&Config{}")},
		"removed": {with, without, use("")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := tempPackage(t, map[string]string{"app/reg.go": regFile(decls, c.before)})
			out := filepath.Join(dir, "container_gen.go")
			for _, step := range []map[string]string{
				{},
				{"reg.go": regFile(decls, c.after), "use.go": c.use},
			} {
				for file, body := range step {
					if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				src, err := generate(dir, "app", out, develVersion)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(out, src, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("go", "vet", ".")
			cmd.Dir = dir
			if outp, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("the package does not compile after regeneration:\n%s", outp)
			}
		})
	}
}
