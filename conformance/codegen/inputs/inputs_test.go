package inputs_test

import (
	"errors"
	"testing"

	"github.com/gonewx/godi"
	"github.com/gonewx/godi/conformance/codegen/inputs"
	"github.com/gonewx/godi/runtime"
)

// Both providers must treat inputs alike.
func providers() map[string]func(*inputs.Conn, inputs.Namer) (godi.Provider, error) {
	return map[string]func(*inputs.Conn, inputs.Namer) (godi.Provider, error){
		"codegen": func(c *inputs.Conn, n inputs.Namer) (godi.Provider, error) {
			root, err := inputs.NewRoot(c, n)
			if err != nil {
				return nil, err
			}
			return root, nil
		},
		"runtime": func(c *inputs.Conn, n inputs.Namer) (godi.Provider, error) {
			b := runtime.NewBuilder()
			runtime.AddInput(b, c)
			runtime.AddInput(b, n)
			runtime.AddSingleton(b, func(godi.Provider) inputs.Namer { return inputs.Fixed("built") })
			runtime.AddSingleton(b, func(p godi.Provider) *inputs.Store {
				return inputs.NewStore(godi.GetRequired[*inputs.Conn](p), godi.GetServices[inputs.Namer](p))
			})
			runtime.AddScoped(b, func(p godi.Provider) *inputs.Session {
				return inputs.NewSession(godi.GetRequired[*inputs.Conn](p))
			})
			return b.Build()
		},
	}
}

func TestSpecInputs(t *testing.T) {
	for name, build := range providers() {
		t.Run(name, func(t *testing.T) {
			conn := &inputs.Conn{}
			p, err := build(conn, inputs.Fixed("given"))
			if err != nil {
				t.Fatal(err)
			}
			store := godi.GetRequired[*inputs.Store](p)
			if store.Conn != conn || godi.GetRequired[*inputs.Conn](p) != conn {
				t.Error("the input is not shared")
			}
			if len(store.Names) != 2 || store.Names[0].Name() != "given" || store.Names[1].Name() != "built" {
				t.Errorf("Names = %v, want given, built", store.Names)
			}
			if got := godi.GetRequired[inputs.Namer](p).Name(); got != "built" {
				t.Errorf("GetRequired[Namer] = %q, want the last registration", got)
			}
			scope := p.CreateScope()
			if godi.GetRequired[*inputs.Session](scope).Conn != conn {
				t.Error("the scope does not see the input")
			}
			if err := errors.Join(scope.Close(), p.Close()); err != nil {
				t.Fatal(err)
			}
			if conn.Closed != 0 {
				t.Errorf("the input was closed %d times", conn.Closed)
			}
		})
	}
}

func TestSpecNilInput(t *testing.T) {
	for name, build := range providers() {
		t.Run(name, func(t *testing.T) {
			if p, err := build(nil, inputs.Fixed("given")); p != nil || !errors.Is(err, godi.ErrNilInput) {
				t.Errorf("provider %v, error %v; want ErrNilInput", p, err)
			}
			if p, err := build(&inputs.Conn{}, nil); p != nil || !errors.Is(err, godi.ErrNilInput) {
				t.Errorf("provider %v, error %v; want ErrNilInput", p, err)
			}
		})
	}
}
