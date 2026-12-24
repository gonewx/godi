package main

import (
	"strings"
	"testing"
)

// Code outside the container's package reaches the typed accessors of a scope.
func TestTypedScopeFromAnotherPackage(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": regFile(`
type Session struct{ closed bool }
func NewSession() *Session { return &Session{} }
func (s *Session) Close() error { s.closed = true; return nil }
func (s *Session) Closed() bool { return s.closed }
type Fresh struct{}
func NewFresh() *Fresh { return &Fresh{} }
`, `
	godi.AddScoped[*Session, Session](r)
	godi.AddTransient[*Fresh, Fresh](r)`),
		"app/reg_test.go": `package app_test

import (
	"errors"
	"testing"

	"github.com/gonewx/godi"
	"tmpmod/app"
)

func TestScope(t *testing.T) {
	root, err := app.NewRoot()
	if err != nil {
		t.Fatal(err)
	}
	var sc *app.RootScope = root.NewScope()
	session := sc.Session()
	if session != godi.GetRequired[*app.Session](sc) || sc.NewFresh() == nil {
		t.Error("the accessors disagree with Get")
	}
	var nested *app.RootScope = sc.NewScope()
	if nested.Session() == session {
		t.Error("a nested scope shares scoped instances")
	}
	if _, ok := root.CreateScope().(*app.RootScope); !ok {
		t.Error("CreateScope does not return a *RootScope")
	}
	if _, ok := sc.CreateScope().(*app.RootScope); !ok {
		t.Error("the scope's CreateScope does not return a *RootScope")
	}
	if err := sc.Close(); err != nil || !session.Closed() {
		t.Errorf("Close: error %v, session closed %t", err, session.Closed())
	}
	wantClosed(t, "scope", func() { sc.NewScope() })
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	wantClosed(t, "root", func() { root.NewScope() })
	wantClosed(t, "scope of a closed root", func() { nested.NewScope() })
}

func wantClosed(t *testing.T, name string, call func()) {
	t.Helper()
	defer func() {
		if err, ok := recover().(error); !ok || !errors.Is(err, godi.ErrProviderClosed) {
			t.Errorf("%s: NewScope after Close panicked with %v", name, err)
		}
	}()
	call()
}
`,
	})
}

// A container without scoped or transient services has the same scope API.
func TestTypedScopeOfASingletonContainer(t *testing.T) {
	t.Parallel()
	runTemp(t, map[string]string{
		"app/reg.go": regFile("type A struct{}\nfunc NewA() *A { return &A{} }\n", "\tgodi.AddSingleton[*A, A](r)"),
		"app/reg_test.go": testFile(`
	var sc *RootScope = root.NewScope()
	if sc.NewScope().A() != root.A() {
		t.Error("the scope does not see the singleton")
	}`),
	})
}

func TestTypedScopeFollowsRootName(t *testing.T) {
	t.Parallel()
	dir := tempPackage(t, map[string]string{"app/reg.go": regFile(
		"type RootScope struct{}\nfunc NewRootScope() *RootScope { return &RootScope{} }\n",
		"\tgodi.AddScoped[*RootScope, RootScope](r)")})
	if _, err := generateNamed(dir, "app", "", develVersion, "Root"); err == nil ||
		!strings.Contains(err.Error(), "RootScope is already declared here") || !strings.Contains(err.Error(), "-root") {
		t.Errorf("error = %v, want the taken name reported", err)
	}
	src, err := generateNamed(dir, "app", "", develVersion, "App")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "func (r *App) NewScope() *AppScope {") {
		t.Errorf("no NewScope returning *AppScope in:\n%s", src)
	}
}

func TestServiceTakingTheNameOfNewScopeIsRejected(t *testing.T) {
	t.Parallel()
	wantRejected(t, map[string]string{"app/reg.go": regFile(
		"type Scope struct{}\nfunc NewScope() *Scope { return &Scope{} }\n",
		"\tgodi.AddTransient[*Scope, Scope](r)")}, "Scope", "NewScope")
	wantRejected(t, map[string]string{"app/reg.go": regFile(
		"type NewScope struct{}\nfunc NewNewScope() *NewScope { return &NewScope{} }\n",
		"\tgodi.AddSingleton[*NewScope, NewScope](r)")}, "NewScope")

	// Only a transient called Scope gets a method called NewScope.
	if _, err := generateTemp(t, map[string]string{"app/reg.go": regFile(
		"type Scope struct{}\nfunc NewScope() *Scope { return &Scope{} }\n",
		"\tgodi.AddScoped[*Scope, Scope](r)")}); err != nil {
		t.Errorf("a scoped service called Scope: %v", err)
	}
}
