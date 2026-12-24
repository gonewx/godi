package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A dependency that does not compile is the error to report, not the services
// whose types it left invalid.
func TestBrokenDependencyIsReported(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"dep/dep.go": "package dep\n\ntype Conn struct{ x Missing }\n\nfunc New() Undefined { return nil }\n",
		"app/reg.go": `package app

import (
	"github.com/gonewx/godi"
	"tmpmod/dep"
)

type A struct{}

func NewA(c *dep.Gone) *A { return &A{} }

func register(r *godi.Registry) {
	godi.AddSingleton[*A, A](r)
	godi.AddSingletonFactory[*dep.Conn](r, func(godi.Provider) *dep.Conn { return nil })
}
`,
	}
	wantRejected(t, files, "dep.go:3", "Missing")

	// A broken part of the dependency that no registration touches is left for
	// the compiler to report.
	files["app/reg.go"] = strings.Replace(files["app/reg.go"], "dep.Gone", "dep.Conn", 1)
	if _, err := generateTemp(t, files); err != nil {
		t.Errorf("generation rejected: %v", err)
	}
}

// go list reports an unresolvable import once, at the first file using it. With
// a previous container in the directory that is the generated file, and the
// error must not be dismissed as a stale product.
func TestMissingModuleWithPreviousContainer(t *testing.T) {
	t.Parallel()
	dir := tempPackage(t, map[string]string{
		"app/container_gen.go": generatedHeader + "\npackage app\n\nimport \"github.com/gonewx/godi\"\n\ntype Root struct{ godi.Provider }\n",
		"app/reg.go":           regFile("type A struct{}\nfunc NewA() *A { return &A{} }\n", "\tgodi.AddSingleton[*A, A](r)"),
	})
	mod := filepath.Join(filepath.Dir(dir), "go.mod")
	if err := os.WriteFile(mod, []byte("module tmpmod\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := generate(dir, "app", filepath.Join(dir, "container_gen.go"), develVersion)
	if err == nil {
		t.Fatal("generation succeeded without godi")
	}
	if !strings.Contains(err.Error(), "failed to load") || !strings.Contains(err.Error(), "github.com/gonewx/godi") {
		t.Errorf("error does not report the missing module:\n%v", err)
	}
	if strings.Contains(err.Error(), "marker") {
		t.Errorf("error blames the markers:\n%v", err)
	}
}

// An implementation that does not fit its service type is reported at the
// registration, with the reason.
func TestImplementationMismatchPointsAtTheRegistration(t *testing.T) {
	t.Parallel()
	src := regFile(`
type IFoo interface{ Foo(); Bar() }
type Foo struct{}
func NewFoo() *Foo { return &Foo{} }
func (*Foo) Foo() {}
type ByValue struct{}
func NewByValue() ByValue { return ByValue{} }
func (*ByValue) Foo() {}
func (*ByValue) Bar() {}
`, "\tgodi.AddSingleton[IFoo, Foo](r)\n\tgodi.AddKeyedTransient[IFoo, ByValue](r, \"k\")")
	line := func(marker string) string {
		return fmt.Sprintf("reg.go:%d:", strings.Count(src[:strings.Index(src, marker)], "\n")+1)
	}
	wantRejected(t, map[string]string{"app/reg.go": src},
		line("godi.AddSingleton"), "NewFoo returns *Foo", "missing method Bar",
		line("godi.AddKeyedTransient"), "NewByValue returns ByValue", "pointer receiver")
}

// One missing registration is one error, however many services need it.
func TestMissingDependencyIsReportedOnce(t *testing.T) {
	t.Parallel()
	var d, b strings.Builder
	d.WriteString("type Clock interface{ Now() int }\ntype L0 struct{}\nfunc NewL0(Clock) *L0 { return &L0{} }\n")
	b.WriteString("\tgodi.AddSingleton[*L0, L0](r)\n")
	for i := 1; i < 12; i++ {
		fmt.Fprintf(&d, "type L%d struct{}\nfunc NewL%d(*L%d) *L%d { return &L%d{} }\n", i, i, i-1, i, i)
		fmt.Fprintf(&b, "\tgodi.AddSingleton[*L%d, L%d](r)\n", i, i)
	}
	_, err := generateTemp(t, map[string]string{"app/reg.go": regFile(d.String(), b.String())})
	if err == nil {
		t.Fatal("generation succeeded")
	}
	if n := strings.Count(err.Error(), "missing dependency"); n != 1 {
		t.Errorf("%d missing-dependency lines, want 1:\n%v", n, err)
	}
	for _, want := range []string{`"L0"`, "Clock", "11 other services", "L1", "L11"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s:\n%v", want, err)
		}
	}
}
