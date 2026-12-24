package activator_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gonewx/godi"
	"github.com/gonewx/godi/activator"
	"github.com/gonewx/godi/runtime"
)

type greeter interface{ Greet() string }

type hello struct{ parts []string }

func (h *hello) Greet() string { return strings.Join(h.parts, "+") }

func emptyProvider(t *testing.T) godi.Provider {
	t.Helper()
	b := runtime.NewBuilder()
	runtime.AddSingleton(b, func(godi.Provider) int { return 7 })
	p, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// create runs the same activation through CreateInstance and CreateFactory.
func create[T any](t *testing.T, ctors []any, args ...any) map[string]func() (T, error) {
	t.Helper()
	p := emptyProvider(t)
	return map[string]func() (T, error){
		"CreateInstance": func() (T, error) { return activator.CreateInstance[T](p, ctors, args...) },
		"CreateFactory": func() (T, error) {
			types := make([]reflect.Type, len(args))
			for i, a := range args {
				types[i] = reflect.TypeOf(a)
			}
			f, err := activator.CreateFactory[T](ctors, types...)
			if err != nil {
				var zero T
				return zero, err
			}
			return f(p, args...)
		},
	}
}

func TestConstructorErrorSurvivesNilInterfaceResult(t *testing.T) {
	cause := errors.New("refused")
	for name, run := range create[greeter](t, []any{func() (greeter, error) { return nil, cause }}) {
		t.Run(name, func(t *testing.T) {
			if _, err := run(); !errors.Is(err, cause) {
				t.Errorf("got %v, want the constructor's error", err)
			}
		})
	}
}

// A longer constructor that ignores an explicit argument must not hide a
// shorter one that takes them all.
func TestShorterConstructorTakingAllArgsWins(t *testing.T) {
	type sized struct{ s string }
	ctors := []any{
		func(int, *struct{}) *sized { return &sized{"unusable"} },
		func(n int, m int) *sized { return &sized{"ignores the argument"} },
		func(s string) *sized { return &sized{s} },
	}
	got, err := activator.CreateInstance[*sized](emptyProvider(t), ctors, "arg")
	if err != nil {
		t.Fatal(err)
	}
	if got.s != "arg" {
		t.Errorf("got %q", got.s)
	}
}

func TestVariadicConstructor(t *testing.T) {
	ctors := []any{func(n int, parts ...string) *hello {
		if n != 7 {
			panic("dependency not injected")
		}
		return &hello{parts}
	}}
	for want, args := range map[string][]any{"": nil, "a": {"a"}, "a+b": {"a", "b"}} {
		for name, run := range create[greeter](t, ctors, args...) {
			t.Run(name+"/"+want, func(t *testing.T) {
				g, err := run()
				if err != nil {
					t.Fatal(err)
				}
				if g.Greet() != want {
					t.Errorf("got %q, want %q", g.Greet(), want)
				}
			})
		}
	}
}
