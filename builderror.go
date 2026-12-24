package godi

import (
	"errors"
	"fmt"
)

// ErrCircularDependency is the sentinel a generated container panics with
// (wrapped by CircularDependencyError) when a service is requested while it is
// still being constructed. Form-B factories are opaque to the generator, so a
// cycle that passes through them can only be detected at construction time.
var ErrCircularDependency = errors.New("godi: circular dependency")

// ErrNilInput is what the error of NewRoot matches when an input that must not
// be nil is (see AddInput).
var ErrNilInput = errors.New("godi: nil input")

// NilInputError builds the error NewRoot returns for a nil input of the named
// type. Generated code calls it, so the emitted file needs no fmt import.
func NilInputError(typeName string) error {
	return fmt.Errorf("%w: the %s passed to the container is nil", ErrNilInput, typeName)
}

// CircularDependencyError builds the panic value a generated lazy accessor uses
// when it is re-entered for service before that service finished constructing.
// Generated code calls this helper instead of building the error itself, so the
// emitted file needs no fmt/errors import (mirrors ProviderClosedError).
func CircularDependencyError(service string) error {
	return fmt.Errorf("%w: %s is already being constructed", ErrCircularDependency, service)
}

// ServiceBuildError is BuildError for a failure while service was being
// constructed: the message names it, so a panic such as a nil dereference in a
// constructor can be traced to a registration. An empty service gives the same
// result as BuildError.
func ServiceBuildError(service string, recovered any) error {
	if service == "" {
		return BuildError(recovered)
	}
	if e, ok := recovered.(error); ok {
		return fmt.Errorf("godi: container build failed: constructing %s: %w", service, e)
	}
	return fmt.Errorf("godi: container build failed: constructing %s: %v", service, recovered)
}

// BuildError converts a value recovered from a panic during a generated
// NewRoot into the error NewRoot returns. An error value stays reachable through
// errors.Is / errors.As; any other value is formatted with %v.
func BuildError(recovered any) error {
	if e, ok := recovered.(error); ok {
		return fmt.Errorf("godi: container build failed: %w", e)
	}
	return fmt.Errorf("godi: container build failed: %v", recovered)
}
