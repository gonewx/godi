package plan

import "fmt"

// Lifetime distinguishes the three DI lifetimes (AD-1). This story only
// exercises Singleton, but Scoped and Transient are defined now so that
// Validate's captured-dependency check (Epic 5) can reference them without
// a model change.
type Lifetime int

const (
	Singleton Lifetime = iota
	Scoped
	Transient
)

// String returns a human-readable label used in validation error messages.
func (l Lifetime) String() string {
	switch l {
	case Singleton:
		return "Singleton"
	case Scoped:
		return "Scoped"
	case Transient:
		return "Transient"
	default:
		return fmt.Sprintf("Lifetime(%d)", int(l))
	}
}

// Service describes a single registration in the plan. The string fields
// (GoType, Ctor) are the genlib emit inputs — NOT the canonical type-fact
// source. AD-7: canonical facts come from go/types; these strings are
// deterministically produced by the static analyzer (Story 2.1).
type Service struct {
	Name     string
	GoType   string
	Ctor     string
	Lifetime Lifetime
	// Deps lists the service Names this service's constructor depends on, in
	// left-to-right signature order. genlib emits each as the access expression
	// of that dependency (its accessor, or New<Dep>() for a transient) in the
	// constructor call (Story 2.1).
	Deps []string
	// Variadic records that the constructor's last parameter is variadic and the
	// last entry of Deps, a "[]"-dependency, supplies its elements. A variadic
	// parameter whose element type has no registration has no entry in Deps.
	Variadic bool
	// CtorErr records whether the constructor has a trailing error return. It is
	// an EMIT INPUT (AD-7): the static analyzer (cmd/godi-gen, Task 3) derives it
	// from the constructor's *types.Signature, and genlib uses it to switch
	// between `v := Ctor(...)` and the comma-err `v, err := Ctor(...)` form.
	CtorErr bool
	// FactoryExpr holds the form-B factory argument expression (source text,
	// rewritten by the generator for the emitted package: helper type
	// parameters closed, package qualifiers remapped to the emitted file's
	// import identifiers) when this service was registered via
	// Add{Lifetime}Factory. When non-empty, genlib inlines it as
	// `v := (FactoryExpr)(r)` (D-2) instead of discovering a New{Impl}
	// constructor; Deps then carries only the services the factory body Gets,
	// for Validate's missing / cycle / captive checks, and is never rendered as
	// call arguments.
	FactoryExpr string
	// Disposable records whether the implementation satisfies io.Closer, derived
	// statically via types.Implements (AD-11). Story 2.1 only fills this field;
	// the LIFO disposer that consumes it is Story 2.3.
	Disposable bool
	// AsyncDisposable records whether the implementation satisfies
	// godi.AsyncDisposable (CloseAsync(context.Context) error), derived
	// statically via types.Implements against the REAL interface type read from
	// the godi package (Story 6.3, D-7 — not a hand-synthesized signature, since
	// context.Context is a named type). A service may be BOTH Disposable and
	// AsyncDisposable (a both-disposable); genlib emits disp.TrackAny for either,
	// which dispatches on the dynamic type at run time.
	AsyncDisposable bool
	// Positional records that another registration has the same base name and the
	// same type, so the __<n> suffix that tells them apart depends only on source
	// position. genlib exports no accessor for such a service: adding a
	// registration elsewhere could make the accessor return another instance
	// without any compile error.
	Positional bool
	// Input records that the instance is a parameter of NewRoot (godi.AddInput)
	// rather than something the container builds. Such a service is an unkeyed
	// singleton without Ctor, FactoryExpr or Deps, and is never released.
	Input bool
	// Nilable records that a nil value of an Input is an error: its type is a
	// pointer, interface, func or channel.
	Nilable bool
	// Key holds the key expression source text for keyed registrations (AD-17).
	// Empty = unkeyed service. The generator reads this from the AST via
	// format.Node and emits it as a case expression in the keyed switch.
	Key string
}

// EmptyList is the Deps entry of a collection parameter whose element type has
// no registration and may legitimately have none: it is emitted as a nil slice
// and is no dependency. It cannot be mistaken for a service, because nil is not
// usable as a type name in the generator's input.
const EmptyList = "nil"

// Registry accumulates Service registrations and exposes them for
// validation and code generation.
type Registry struct {
	// Imports lists the third-party / project-local import paths the emitted
	// container needs (service packages whose types appear in field decls,
	// constructor calls, or accessor signatures). An entry is a plain path, or
	// "alias path" (space-separated) when the generator renamed a package whose
	// declared name clashes with another import — emitImports splits on the
	// space and emits `alias "path"`. The codegen pipeline always emits
	// "reflect" and "github.com/gonewx/godi" on its own; Imports carries
	// only the user-supplied service packages. Order is preserved and
	// duplicates deduped at emit time.
	//
	// D3 caveat (AD-7): stringly-typed import paths are an emit input, not the
	// canonical type-fact source. Story 2.1's go/types integration derives
	// them from Info.Instances and writes here.
	Imports []string

	services []Service
	byName   map[string]Service
	byGoType map[string][]string

	keyedServices []Service
	byKeyedGoType map[keyedEntry][]string
}

type keyedEntry struct {
	GoType string
	Key    string
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		byName:        make(map[string]Service),
		byGoType:      make(map[string][]string),
		byKeyedGoType: make(map[keyedEntry][]string),
	}
}

// Service registers s and returns the Registry for chaining.
func (r *Registry) Service(s Service) *Registry {
	r.byName[s.Name] = s
	if s.Key != "" {
		r.keyedServices = append(r.keyedServices, s)
		ke := keyedEntry{GoType: s.GoType, Key: s.Key}
		r.byKeyedGoType[ke] = append(r.byKeyedGoType[ke], s.Name)
	} else {
		r.services = append(r.services, s)
		r.byGoType[s.GoType] = append(r.byGoType[s.GoType], s.Name)
	}
	return r
}

// Services returns all registered services in registration order.
func (r *Registry) Services() []Service {
	out := make([]Service, len(r.services))
	copy(out, r.services)
	return out
}

// Lookup returns the service registered under name, or false if none.
func (r *Registry) Lookup(name string) (Service, bool) {
	s, ok := r.byName[name]
	return s, ok
}

// ServicesByGoType returns all services registered under the given GoType
// string, in registration order. Returns an empty (non-nil) slice when no
// services match.
func (r *Registry) ServicesByGoType(goType string) []Service {
	names := r.byGoType[goType]
	out := make([]Service, 0, len(names))
	for _, n := range names {
		out = append(out, r.byName[n])
	}
	return out
}

// Transients returns all registered unkeyed transient services in registration order.
// Transients have no dependency-ordering need (each New*() is independent), but
// a stable enumeration order is required for deterministic code generation (AD-14).
func (r *Registry) Transients() []Service {
	out := make([]Service, 0)
	for _, s := range r.services {
		if s.Lifetime == Transient {
			out = append(out, s)
		}
	}
	return out
}

// KeyedServices returns all keyed registrations in registration order.
func (r *Registry) KeyedServices() []Service {
	out := make([]Service, len(r.keyedServices))
	copy(out, r.keyedServices)
	return out
}

// KeyedServicesByGoType returns all keyed services registered under the given
// GoType and Key, in registration order.
func (r *Registry) KeyedServicesByGoType(goType, key string) []Service {
	names := r.byKeyedGoType[keyedEntry{GoType: goType, Key: key}]
	out := make([]Service, 0, len(names))
	for _, n := range names {
		out = append(out, r.byName[n])
	}
	return out
}

// KeyedTransients returns keyed transient services in registration order.
func (r *Registry) KeyedTransients() []Service {
	out := make([]Service, 0)
	for _, s := range r.keyedServices {
		if s.Lifetime == Transient {
			out = append(out, s)
		}
	}
	return out
}

// KeyedGoTypes returns the distinct GoType values that have keyed registrations,
// in first-seen order.
func (r *Registry) KeyedGoTypes() []string {
	seen := make(map[string]struct{})
	var out []string
	for _, s := range r.keyedServices {
		if _, ok := seen[s.GoType]; ok {
			continue
		}
		seen[s.GoType] = struct{}{}
		out = append(out, s.GoType)
	}
	return out
}

// KeyedKeysForGoType returns the distinct Key values registered under a GoType,
// in first-seen order.
func (r *Registry) KeyedKeysForGoType(goType string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, s := range r.keyedServices {
		if s.GoType != goType {
			continue
		}
		if _, ok := seen[s.Key]; ok {
			continue
		}
		seen[s.Key] = struct{}{}
		out = append(out, s.Key)
	}
	return out
}
