// Story 2.1 (AC1/AC3) — genlib emit: dependency wiring +
// trailing-error propagation + NewRoot signature evolution (Task 2).
//
// Epic 1's emit wired no-dep singletons as `r.f_X = Ctor()`. This story evolves
// emitNewRoot to (a) wire dependencies as constructor arguments
// (`r.f_X = Ctor(r.f_Dep)`), (b) build a dependency before its dependent (now by
// lazy accessors, which build each dependency on first access), and (c)
// propagate a trailing constructor error up through the new
// `NewRoot() (*Root, error)` signature (D-1). Form B is inlined as
// `r.f_X = (factoryExpr)(r)` (D-2).
//
// The behavioral assertions (dependency args, accessor order, error form, new
// signature) are reinforced by committed golden files for the form-A-with-deps
// and form-B containers (testdata/deps-container.golden, formb-container.golden).
//
// API CONTRACT (unchanged signature, evolved emit shape):
//
//	genlib.Generate(reg *plan.Registry, pkgName string) ([]byte, error)
//	emit shape: NewRoot() (*Root, error); since the lazy-singleton change each
//	singleton is built by its accessor get_X: deps as `v := Ctor(r.get_Dep())`;
//	error ctor as `v, err := Ctor(...); if err != nil { panic(err) }`, which
//	NewRoot recovers and returns as godi.BuildError; form B as
//	`v := (factoryExpr)(r)`.
package genlib_test

import (
	"go/format"
	"strings"
	"testing"

	"github.com/gonewx/godi/internal/genlib"
	"github.com/gonewx/godi/internal/testutil"
	"github.com/gonewx/godi/plan"
)

// depsRegistry is a two-singleton graph where Consumer depends on Dep — the
// minimum-viable dependency wiring case.
func depsRegistry() *plan.Registry {
	reg := plan.NewRegistry()
	reg.Imports = []string{"example.com/svc"}
	reg.Service(plan.Service{
		Name:     "Dep",
		GoType:   "*svc.Dep",
		Ctor:     "svc.NewDep",
		Lifetime: plan.Singleton,
	})
	reg.Service(plan.Service{
		Name:     "Consumer",
		GoType:   "*svc.Consumer",
		Ctor:     "svc.NewConsumer",
		Lifetime: plan.Singleton,
		Deps:     []string{"Dep"},
	})
	return reg
}

// TestGenerateDeps_EmitsDependencyArgumentsThroughAccessors covers 2.1-EMIT-001
// (AC1).
//
// Consumer's accessor must pass its dependency as a constructor argument read
// through Dep's accessor, so Dep is built on demand whatever the trigger order;
// NewRoot triggers both accessors in registration order.
func TestGenerateDeps_EmitsDependencyArgumentsThroughAccessors(t *testing.T) {
	src, err := genlib.Generate(depsRegistry(), "codegen")
	testutil.NoError(t, err)
	code := string(src)

	testutil.True(t, strings.Contains(methodBody(t, code, "func (r *Root) get_Consumer("), "v := svc.NewConsumer(r.get_Dep())"),
		"Consumer's accessor must construct it with its dependency: v := svc.NewConsumer(r.get_Dep())")

	newRoot := methodBody(t, code, "func NewRoot(")
	depIdx := strings.Index(newRoot, "r.get_Dep()")
	consIdx := strings.Index(newRoot, "r.get_Consumer()")
	testutil.True(t, depIdx >= 0 && depIdx < consIdx,
		"NewRoot must trigger singleton accessors in registration order")
}

// TestGenerateDeps_NewRootReturnsError covers 2.1-EMIT-002 (AC1).
//
// NewRoot evolves to (*Root, error) so a constructor's trailing error can
// propagate (D-1: unified signature, one-time evolution across both providers).
func TestGenerateDeps_NewRootReturnsError(t *testing.T) {
	src, err := genlib.Generate(depsRegistry(), "codegen")
	testutil.NoError(t, err)

	testutil.True(t, strings.Contains(string(src), "func NewRoot() (root *Root, err error)"),
		"NewRoot must evolve to (*Root, error) for constructor error propagation (D-1)")
}

// TestGenerateDeps_PropagatesCtorError covers 2.1-EMIT-003 (AC1).
//
// A singleton whose constructor returns a trailing error (CtorErr) must be
// emitted in comma-err form inside its accessor, panicking with the error, and
// NewRoot's recover must return it wrapped by godi.BuildError so the error
// propagates out of NewRoot (AD-8 error pass-through, reachable via errors.Is).
func TestGenerateDeps_PropagatesCtorError(t *testing.T) {
	reg := plan.NewRegistry()
	reg.Imports = []string{"example.com/svc"}
	reg.Service(plan.Service{
		Name:     "Fallible",
		GoType:   "*svc.Fallible",
		Ctor:     "svc.NewFallible",
		Lifetime: plan.Singleton,
		CtorErr:  true,
	})

	src, err := genlib.Generate(reg, "codegen")
	testutil.NoError(t, err)
	code := string(src)

	accessor := methodBody(t, code, "func (r *Root) get_Fallible(")
	testutil.True(t, strings.Contains(accessor, "v, err := svc.NewFallible()\n\tif err != nil {\n\t\tpanic(err)\n\t}"),
		"error-returning ctor must use comma-err form and panic with the error:\n"+accessor)
	testutil.True(t, strings.Contains(methodBody(t, code, "func NewRoot("), "root, err = nil, godi.ServiceBuildError(r.failed, rec)"),
		"a trailing-error ctor must propagate the error up from NewRoot")
}

// TestGenerateDeps_OutputIsFormattedAndHeaded covers 2.1-EMIT-005 (AC3).
//
// Regardless of dependency wiring, the emitted source stays gofmt-legal and
// keeps the canonical "Code generated by" header (regression guard).
func TestGenerateDeps_OutputIsFormattedAndHeaded(t *testing.T) {
	src, err := genlib.Generate(depsRegistry(), "codegen")
	testutil.NoError(t, err)

	_, fmtErr := format.Source(src)
	testutil.NoError(t, fmtErr)

	first := strings.SplitN(string(src), "\n", 2)[0]
	testutil.True(t, strings.HasPrefix(first, "// Code generated by"),
		"first line must be the '// Code generated by ...; DO NOT EDIT.' header")
}

// TestGenerateDeps_FormADepsGolden covers 2.1-EMIT-001/002 (AC1) as a byte-stable
// golden — the form-A-with-dependency container is the canonical emit shape this
// story delivers (Task 2). Run with -update-golden to (re)create the golden.
func TestGenerateDeps_FormADepsGolden(t *testing.T) {
	src, err := genlib.Generate(depsRegistry(), "codegen")
	testutil.NoError(t, err)
	testutil.Golden(t, "deps-container", src)
}

// TestGenerateDeps_FormBInlineGolden covers the form-B escape hatch (D-2): the
// factory expression is inlined as `v := (factoryExpr)(r)` in the singleton's
// accessor, byte-stable via a
// golden. FactoryExpr here is supplied directly as ALREADY-PACKAGE-QUALIFIED
// source text (svc.IWidget / svc.NewWidget) to pin genlib's emit shape for a
// well-formed input.
//
// NOTE: this is a genlib-LAYER unit test of emit only. It does NOT exercise the
// real cmd/godi-gen, which currently inlines the factory expression WITHOUT
// package-qualifying registration-package-local identifiers (a deferred form-B
// limitation; see deferred-work.md). So this passing golden must not be read as
// evidence that form-B codegen is end-to-end compilable.
func TestGenerateDeps_FormBInlineGolden(t *testing.T) {
	reg := plan.NewRegistry()
	reg.Imports = []string{"example.com/svc"}
	reg.Service(plan.Service{
		Name:        "Widget",
		GoType:      "svc.IWidget",
		Lifetime:    plan.Singleton,
		FactoryExpr: "func(p godi.Provider) svc.IWidget { return svc.NewWidget() }",
	})

	src, err := genlib.Generate(reg, "codegen")
	testutil.NoError(t, err)

	testutil.True(t, strings.Contains(string(src),
		"v := (func(p godi.Provider) svc.IWidget { return svc.NewWidget() })(r)"),
		"form-B factory expression must be inlined as (factoryExpr)(r)")
	testutil.Golden(t, "formb-container", src)
}
