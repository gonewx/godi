package runtime_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gonewx/godi"
	"github.com/gonewx/godi/runtime"
)

type namedCloser struct {
	name string
	log  *[]string
	err  error
	boom any
}

func (c *namedCloser) Close() error {
	*c.log = append(*c.log, c.name)
	if c.boom != nil {
		panic(c.boom)
	}
	return c.err
}

type namedAsyncCloser struct {
	name string
	log  *[]string
}

func (c *namedAsyncCloser) CloseAsync(context.Context) error {
	*c.log = append(*c.log, c.name)
	return nil
}

// A panicking Close must not keep the remaining items from being released, and
// is reported like an error.
func TestDisposer_PanickingCloseDoesNotStopTheRest(t *testing.T) {
	cause := errors.New("boom")
	for name, closeAll := range map[string]func(*runtime.Disposer) error{
		"sync":  (*runtime.Disposer).CloseAll,
		"async": func(d *runtime.Disposer) error { return d.CloseAllAsync(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			var log []string
			d := runtime.NewDisposer()
			d.TrackAny(&namedCloser{name: "first", log: &log})
			d.TrackAny(&namedCloser{name: "second", log: &log, boom: cause})
			d.TrackAny(&namedCloser{name: "third", log: &log})

			err := closeAll(d)
			if got := strings.Join(log, ","); got != "third,second,first" {
				t.Errorf("released %q, want third,second,first", got)
			}
			if !errors.Is(err, cause) {
				t.Errorf("error %v does not wrap the panic value", err)
			}
			if err == nil || !strings.Contains(err.Error(), "namedCloser") {
				t.Errorf("error %v does not name the type that panicked", err)
			}
		})
	}
}

func TestClose_PanicIsReturnedAgainOnSecondClose(t *testing.T) {
	var log []string
	b := runtime.NewBuilder()
	runtime.AddSingleton(b, func(godi.Provider) *namedCloser {
		return &namedCloser{name: "x", log: &log, boom: "boom"}
	})
	p, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	if first, second := p.Close(), p.Close(); first == nil || !errors.Is(second, first) {
		t.Errorf("Close returned %v, then %v; want the same error twice", first, second)
	}
}

// A singleton that only implements AsyncDisposable is released when a later
// one fails to build; nobody else holds a reference to it.
func TestBuild_FailureReleasesAsyncOnlySingletons(t *testing.T) {
	var log []string
	b := runtime.NewBuilder()
	runtime.AddSingleton(b, func(godi.Provider) *namedAsyncCloser {
		return &namedAsyncCloser{name: "async", log: &log}
	})
	runtime.AddSingleton(b, func(p godi.Provider) string {
		godi.GetRequired[*namedAsyncCloser](p)
		panic("no")
	})
	if _, err := b.Build(); err == nil {
		t.Fatal("Build succeeded")
	}
	if len(log) != 1 {
		t.Errorf("released %v, want the async-only singleton once", log)
	}
}

func TestBuild_ErrorWrapsThePanicValue(t *testing.T) {
	cause := errors.New("no database")
	b := runtime.NewBuilder()
	runtime.AddSingleton(b, func(godi.Provider) string { panic(cause) })
	if _, err := b.Build(); !errors.Is(err, cause) {
		t.Errorf("Build error %v does not wrap the cause", err)
	}
}

// Singletons are built in registration order, so they are released in reverse
// registration order.
func TestBuild_SingletonOrderIsRegistrationOrder(t *testing.T) {
	type a struct{ *namedCloser }
	type b struct{ *namedCloser }
	type c struct{ *namedCloser }
	type d struct{ *namedCloser }
	type e struct{ *namedCloser }
	for range 20 {
		var log []string
		mk := func(n string) *namedCloser { return &namedCloser{name: n, log: &log} }
		bld := runtime.NewBuilder()
		runtime.AddSingleton(bld, func(godi.Provider) a { return a{mk("a")} })
		runtime.AddSingleton(bld, func(godi.Provider) b { return b{mk("b")} })
		runtime.AddSingleton(bld, func(godi.Provider) c { return c{mk("c")} })
		runtime.AddKeyedSingleton(bld, 1, func(godi.Provider) d { return d{mk("d")} })
		runtime.AddKeyedSingleton(bld, 2, func(godi.Provider) e { return e{mk("e")} })
		p, err := bld.Build()
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(log, ""); got != "edcba" {
			t.Fatalf("release order %q, want edcba", got)
		}
	}
}

// A cycle through scoped services panics with ErrCircularDependency instead of
// overflowing the stack, whichever call enters it, and the scope stays usable.
func TestScope_CycleIsReported(t *testing.T) {
	b := runtime.NewBuilder()
	runtime.AddScoped(b, func(p godi.Provider) *cycleA {
		godi.GetRequired[*cycleB](p)
		return &cycleA{}
	})
	runtime.AddScoped(b, func(p godi.Provider) *cycleB {
		godi.GetServices[*cycleA](p)
		return &cycleB{}
	})
	runtime.AddKeyedScoped(b, "k", func(p godi.Provider) *cycleA {
		return godi.GetRequiredKeyed[*cycleA](p, "k")
	})
	runtime.AddScoped(b, func(godi.Provider) string { return "ok" })
	root, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]func(godi.Provider){
		"Get":         func(p godi.Provider) { godi.Get[*cycleA](p) },
		"GetServices": func(p godi.Provider) { godi.GetServices[*cycleB](p) },
		"GetKeyed":    func(p godi.Provider) { godi.GetKeyed[*cycleA](p, "k") },
	}
	for name, call := range calls {
		for where, p := range map[string]godi.Provider{"root": root, "scope": root.CreateScope()} {
			t.Run(name+"/"+where, func(t *testing.T) {
				for range 2 {
					func() {
						defer func() {
							err, _ := recover().(error)
							if !errors.Is(err, godi.ErrCircularDependency) {
								t.Errorf("panic value %v is not ErrCircularDependency", err)
							}
						}()
						call(p)
					}()
				}
				if got := godi.GetRequired[string](p); got != "ok" {
					t.Errorf("got %q after the cycle", got)
				}
			})
		}
	}
}

// A key that cannot be compared can match no registration. The generated
// container answers such a query with a miss, so the runtime provider does too.
func TestUnhashableKey(t *testing.T) {
	b := runtime.NewBuilder()
	runtime.AddKeyedSingleton(b, "k", func(godi.Provider) string { return "v" })
	root, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	typ := reflect.TypeFor[string]()
	for name, p := range map[string]godi.Provider{"root": root, "scope": root.CreateScope()} {
		t.Run(name, func(t *testing.T) {
			key := []int{1}
			if p.IsKeyedService(typ, key) {
				t.Error("IsKeyedService = true")
			}
			if v := p.GetKeyedService(typ, key); v != nil {
				t.Errorf("GetKeyedService = %v", v)
			}
			if v := p.GetKeyedServices(typ, key); len(v) != 0 {
				t.Errorf("GetKeyedServices = %v", v)
			}
		})
	}

	t.Run("registration", func(t *testing.T) {
		defer func() {
			err, _ := recover().(error)
			if err == nil || !strings.Contains(err.Error(), "[]int") || !strings.Contains(err.Error(), "string") {
				t.Errorf("panic value %v does not name the key type and the service type", err)
			}
		}()
		runtime.AddKeyedTransient(runtime.NewBuilder(), []int{1}, func(godi.Provider) string { return "" })
	})
}
