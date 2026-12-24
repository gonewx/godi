package main

import (
	"strings"
	"testing"

	"github.com/gonewx/godi/internal/testutil"
)

func TestGenerator_FormBConcretePointerServiceTypes(t *testing.T) {
	t.Parallel()
	src, err := generate("testdata/concretefactory", "codegen", "", develVersion)
	testutil.NoError(t, err)

	code := string(src)
	for _, want := range []string{
		"func (r *Root) get_Ptr_Config() *concretefactory.Config {",
		"func (r *Root) NewPtr_Child() *concretefactory.Child",
		"case reflect.TypeFor[*concretefactory.Config]():",
		"case reflect.TypeFor[*concretefactory.Child]():",
		"godi.GetRequired[*concretefactory.Config](p)",
	} {
		testutil.True(t, strings.Contains(code, want), "missing generated concrete-pointer support: "+want)
	}
}

func TestGenerator_FormBConcretePointerOutputCompiles(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping subprocess (go vet) compile check in -short mode")
	}

	dir := fixtureCopy(t, "concretefactory")
	src, err := generate(dir, "compilecheck", "", develVersion)
	testutil.NoError(t, err)
	vetOutput(t, dir, src)
}
