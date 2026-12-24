package runtime_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/gonewx/godi"
	"github.com/gonewx/godi/runtime"
)

func TestInputIsResolvedAndNotClosed(t *testing.T) {
	var log []string
	in := &namedCloser{name: "input", log: &log}
	b := runtime.NewBuilder()
	runtime.AddInput(b, in)
	runtime.AddSingleton(b, func(godi.Provider) *strings.Builder { return &strings.Builder{} })
	p, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	if godi.GetRequired[*namedCloser](p) != in || godi.GetRequired[*namedCloser](p.CreateScope()) != in {
		t.Error("the input is not what resolves")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if len(log) != 0 {
		t.Errorf("Close released the input: %v", log)
	}
}

func TestInputIsNotClosedByAFailedBuild(t *testing.T) {
	var log []string
	b := runtime.NewBuilder()
	runtime.AddInput(b, &namedCloser{name: "input", log: &log})
	runtime.AddSingleton(b, func(godi.Provider) int { panic("no") })
	if _, err := b.Build(); err == nil {
		t.Fatal("Build succeeded")
	}
	if len(log) != 0 {
		t.Errorf("the failed build released the input: %v", log)
	}
}

func TestNilInputFailsBuildBeforeAnySingleton(t *testing.T) {
	built := 0
	early := func(b *runtime.Builder) {
		runtime.AddSingleton(b, func(godi.Provider) int { built++; return 1 })
	}
	for name, add := range map[string]func(*runtime.Builder){
		"pointer":   func(b *runtime.Builder) { runtime.AddInput[*strings.Builder](b, nil) },
		"interface": func(b *runtime.Builder) { runtime.AddInput[error](b, nil) },
		"func":      func(b *runtime.Builder) { runtime.AddInput[func()](b, nil) },
		"channel":   func(b *runtime.Builder) { runtime.AddInput[chan int](b, nil) },
	} {
		b := runtime.NewBuilder()
		early(b)
		add(b)
		if p, err := b.Build(); p != nil || !errors.Is(err, godi.ErrNilInput) {
			t.Errorf("%s: provider %v, error %v", name, p, err)
		}
	}
	if built != 0 {
		t.Errorf("%d singletons were built", built)
	}

	b := runtime.NewBuilder()
	runtime.AddInput[[]string](b, nil)
	runtime.AddInput[map[string]int](b, nil)
	p, err := b.Build()
	if err != nil {
		t.Fatalf("nil slice and map are empty collections: %v", err)
	}
	if _, ok := godi.Get[[]string](p); !ok {
		t.Error("a nil slice input must resolve")
	}
}

func TestInputDeclaredTwiceFailsBuild(t *testing.T) {
	b := runtime.NewBuilder()
	runtime.AddInput(b, 1)
	runtime.AddInput(b, 2)
	if _, err := b.Build(); err == nil || !strings.Contains(err.Error(), "int") {
		t.Errorf("error = %v, want the repeated input reported", err)
	}
}
