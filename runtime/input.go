package runtime

import (
	"fmt"
	"reflect"

	"github.com/gonewx/godi"
)

// input marks a factory result as a value the caller owns, which the provider
// must not track for disposal.
type input struct{ value any }

// AddInput registers a value the caller owns, the counterpart of the generated
// container's godi.AddInput. It resolves like a singleton instance but, unlike
// one added with AddSingletonInstance, is never closed by the provider.
//
// Build returns an error matching godi.ErrNilInput, before it builds anything,
// when a pointer, interface, func or channel input is nil, and an error when a
// type is added as an input twice.
func AddInput[T any](b *Builder, value T) *Builder {
	t := reflect.TypeFor[T]()
	b.addDescriptor(serviceDescriptor{
		serviceType: t,
		lifetime:    Singleton,
		factory:     func(godi.Provider) any { return input{value: value} },
	})
	if b.inputErr == nil {
		switch {
		case b.inputs[t]:
			b.inputErr = fmt.Errorf("godi: %s is added as an input more than once", t)
		case isNilInput(reflect.ValueOf(&value).Elem()):
			b.inputErr = godi.NilInputError(t.String())
		}
	}
	if b.inputs == nil {
		b.inputs = make(map[reflect.Type]bool)
	}
	b.inputs[t] = true
	return b
}

// isNilInput reports whether v is nil and of a kind for which that is an error.
func isNilInput(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}
