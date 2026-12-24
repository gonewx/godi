package genlib

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"go/types"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gonewx/godi/plan"
)

// DevelVersion is the generator version written into the header when the
// caller supplies none: a generator built without a module version (a
// `go run` or `go test` inside this repository).
const DevelVersion = "(devel)"

// Option adjusts what Generate emits without being part of the registration
// graph.
type Option func(*options)

type options struct {
	generatorVersion string
	rootName         string
}

// DefaultRootName is the name of the generated container type.
const DefaultRootName = "Root"

// WithRootName renames the container type, and with it every package-level name
// the emitted file declares (DeclaredNames). name must be an exported
// identifier; an empty one means DefaultRootName.
func WithRootName(name string) Option {
	return func(o *options) { o.rootName = name }
}

// DeclaredNames lists the package-level names a container whose type is called
// root may declare. They must be free in the package it is emitted into.
func DeclaredNames(root string) []string {
	return []string{root, "New" + root, scopeName(root), typeIndexName(root)}
}

// scopeName and typeIndexName derive the other names from root's.
func scopeName(root string) string { return root + "Scope" }

func typeIndexName(root string) string { return lowerFirst(root) + "TypeIndex" }

func lowerFirst(s string) string {
	c, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(c)) + s[n:]
}

// WithGeneratorVersion sets the generator version written on the second header
// line. An empty version is written as DevelVersion.
func WithGeneratorVersion(version string) Option {
	return func(o *options) { o.generatorVersion = version }
}

// Generate is the unique code-emission path (AD-2). It validates the registry
// first; a non-empty Validate result aborts emission and returns nil output +
// error (AD-3: bad graph → zero-byte code, NFR2 hard gate).
//
// The emitted container is a full godi.Provider implementation (AD-16 seven-method
// face) with singletons stored as typed Root fields (AD-1: lifetime = where the
// instance lives). Each singleton is built by its own lazy accessor get_<N>, and
// NewRoot triggers every accessor in registration order, so construction order
// follows first access at run time — form-B factories are opaque to the
// generator, so no static order could be trusted. reflect.Type is used as the
// dispatch key only (Tier B, AD-13); construction is the direct Ctor call,
// never reflect.New / reflect.Value.Call.
//
// Story 2.2 evolves the emit for three lifetimes (AD-1):
//   - Singleton = Root field + lazy accessor (all built before NewRoot returns)
//   - Scoped = Root field (root-level) + scope field (scope-level, D-2), each
//     with its own lazy accessor, built on first resolution within that scope
//   - Transient = New{T}() method on Root and scope (each call new, D-4)
func Generate(reg *plan.Registry, pkgName string, opts ...Option) ([]byte, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.generatorVersion == "" {
		o.generatorVersion = DevelVersion
	}
	if o.rootName == "" {
		o.rootName = DefaultRootName
	}

	if errs := reg.Validate(); len(errs) > 0 {
		return nil, fmt.Errorf("validation failed:\n%s", strings.Join(validationMessages(errs), "\n"))
	}

	// Pre-emit check: detect sanitized field name collisions across all
	// services. Two services whose Names sanitize to the same Go identifier
	// would produce duplicate struct fields → compile error (review F1).
	{
		type fieldOrigin struct {
			name      string
			sanitized string
		}
		fieldSeen := make(map[string]fieldOrigin)
		allSvcs := append(reg.Services(), reg.KeyedServices()...)
		for _, s := range allSvcs {
			sf := sanitizeFieldName(s.Name)
			if prev, dup := fieldSeen[sf]; dup && prev.name != s.Name {
				return nil, fmt.Errorf("field name collision: services %q and %q both "+
					"sanitize to field f_%s; use distinct key expressions that produce "+
					"different identifier suffixes", prev.name, s.Name, sf)
			}
			fieldSeen[sf] = fieldOrigin{name: s.Name, sanitized: sf}
		}
	}

	buf := &emitter{root: o.rootName}
	services := reg.Services()
	singletons := filterByLifetime(services, plan.Singleton)
	scoped := filterByLifetime(services, plan.Scoped)
	transients := reg.Transients()
	hasLifetimes := len(scoped) > 0 || len(transients) > 0
	disposables := hasDisposables(services)

	keyedServices := reg.KeyedServices()
	keyedSingletons := filterByLifetime(keyedServices, plan.Singleton)
	keyedScoped := filterByLifetime(keyedServices, plan.Scoped)
	keyedTransients := reg.KeyedTransients()
	hasKeyed := len(keyedServices) > 0
	if hasKeyed {
		hasLifetimes = true
	}
	if hasDisposables(keyedServices) {
		disposables = true
	}
	// hasAsync gates the emitted `context` import and the CloseAsync methods
	// (D-8) — independent of `disposables` so a purely-sync form-A disposable
	// container emits neither. A form-B service always sets it (its product may
	// be async-disposable).
	hasAsync := hasAsyncDisposables(services) || hasAsyncDisposables(keyedServices)

	emitHeader(buf, pkgName, o.generatorVersion)
	emitImports(buf, reg.Imports, disposables, hasAsync)
	emitTypeIndex(buf, distinctGoTypes(concatServices(services, keyedServices)))
	emitRootStruct(buf, singletons, scoped, disposables, keyedSingletons, keyedScoped)
	emitProviderAssertion(buf)
	emitNewRoot(buf, singletons, keyedSingletons, disposables)
	// Root acts as the root scope, so root-level scoped services get the same
	// accessor as singletons, tracked into Root's disposer.
	for _, s := range concatServices(singletons, keyedSingletons, scoped, keyedScoped) {
		emitLazyAccessor(buf, "r", buf.rename("*Root"), s, "r", reg)
	}

	if hasLifetimes {
		emitTransientMethods(buf, concatServices(transients, keyedTransients), "r", buf.rename("*Root"), reg)
		emitTypedAccessors(buf, singletons, scoped, "r", buf.rename("*Root"))
		emitGenericGetMethods(buf, "r", buf.rename("*Root"))
		emitGetServiceLifetimes(buf, services)
		emitIsServiceLifetimes(buf, services)
	} else {
		emitTypedAccessors(buf, singletons, nil, "r", buf.rename("*Root"))
		emitGenericGetMethods(buf, "r", buf.rename("*Root"))
		emitGetServiceSingletonsOnly(buf, singletons, disposables)
		emitIsServiceSingletonsOnly(buf, singletons)
	}

	// IsKeyedService is an interface method (AD-16 face revised 6→7, Story 3.4), so
	// EVERY container must implement it — including unkeyed ones, where the switch
	// body is empty and only the nil/AnyKey/false lines remain. Emit unconditionally.
	emitIsKeyedService(buf, keyedServices)
	emitGetKeyedServiceFull(buf, keyedServices)
	emitGetKeyedServicesRootFull(buf, reg, services, keyedServices)
	emitCreateScope(buf, hasLifetimes, disposables)
	emitClose(buf, disposables, hasAsync)
	emitScope(buf, singletons, scoped, transients, reg, hasLifetimes, disposables, hasAsync, keyedScoped, keyedTransients)

	src, fmtErr := format.Source(buf.Bytes())
	if fmtErr != nil {
		return nil, fmt.Errorf("format generated code: %w", fmtErr)
	}
	return src, nil
}

// validationMessages renders Validate's errors. Validate attributes a missing
// dependency to every service that needs it, directly or not; here each
// (consumer, missing service) pair becomes one line that names the others.
func validationMessages(errs []error) []string {
	type gap struct{ consumer, missing string }
	affected := make(map[gap][]string)
	gapOf := func(e *plan.MissingDependencyError) gap {
		return gap{e.Chain[len(e.Chain)-2], e.Chain[len(e.Chain)-1]}
	}
	for _, err := range errs {
		if e, ok := errors.AsType[*plan.MissingDependencyError](err); ok && len(e.Chain) > 2 {
			affected[gapOf(e)] = append(affected[gapOf(e)], e.Chain[0])
		}
	}
	var msgs []string
	for _, err := range errs {
		e, ok := errors.AsType[*plan.MissingDependencyError](err)
		if !ok {
			msgs = append(msgs, err.Error())
			continue
		}
		if len(e.Chain) > 2 {
			continue // counted above; the direct consumer has its own error
		}
		msg := e.Error()
		if others := affected[gapOf(e)]; len(others) > 0 {
			const show = 20
			list, noun := others, "services depend"
			if len(others) == 1 {
				noun = "service depends"
			}
			more := ""
			if len(list) > show {
				list, more = list[:show], ", …"
			}
			msg += fmt.Sprintf("; %d other %s on %s: %s%s", len(others), noun, e.Chain[0], strings.Join(list, ", "), more)
		}
		msgs = append(msgs, msg)
	}
	return msgs
}

// emitter accumulates the emitted source and knows the names it declares.
type emitter struct {
	bytes.Buffer
	root string // name of the container type
	// typeIndex numbers the service types from 1 when type switches go through
	// the emitted index map; nil when they compare types directly.
	typeIndex map[string]int
}

var declaredName = regexp.MustCompile(`\b(NewRoot|Root|RootScope)\b`)

// rename replaces the default names in emitter-owned text with the ones derived
// from the container's name.
func (e *emitter) rename(text string) string {
	if e.root == DefaultRootName {
		return text
	}
	return declaredName.ReplaceAllStringFunc(text, func(name string) string {
		switch name {
		case "Root":
			return e.root
		case "NewRoot":
			return "New" + e.root
		default:
			return scopeName(e.root)
		}
	})
}

// printf appends formatted source. The format is written with the default names
// (Root, NewRoot, RootScope) and renamed; text that comes from the user's code only
// ever arrives through args and is left alone.
func (e *emitter) printf(format string, args ...any) {
	fmt.Fprintf(&e.Buffer, e.rename(format), args...)
}

// indexThreshold is the number of service types from which a map lookup plus a
// jump table beats comparing reflect.Type values one after another.
const indexThreshold = 16

// emitTypeIndex writes the map from service type to its number when there are
// enough types for it to pay off, and makes the type switches use it.
func emitTypeIndex(buf *emitter, goTypes []string) {
	if len(goTypes) < indexThreshold {
		return
	}
	buf.typeIndex = make(map[string]int, len(goTypes))
	buf.printf("// %s numbers the service types for the type switches below.\n", typeIndexName(buf.root))
	buf.printf("var %s = map[reflect.Type]int{\n", typeIndexName(buf.root))
	for i, t := range goTypes {
		buf.typeIndex[t] = i + 1
		buf.printf("\treflect.TypeFor[%s](): %d,\n", t, i+1)
	}
	buf.printf("}\n\n")
}

// openTypeSwitch and typeCase write a switch over the reflect.Type parameter t.
func (e *emitter) openTypeSwitch() {
	if e.typeIndex != nil {
		e.printf("\tswitch %s[t] {\n", typeIndexName(e.root))
		return
	}
	e.printf("\tswitch t {\n")
}

func (e *emitter) typeCase(goType string) {
	if e.typeIndex != nil {
		e.printf("\tcase %d: // %s\n", e.typeIndex[goType], goType)
		return
	}
	e.printf("\tcase reflect.TypeFor[%s]():\n", goType)
}

func filterByLifetime(services []plan.Service, lt plan.Lifetime) []plan.Service {
	out := make([]plan.Service, 0, len(services))
	for _, s := range services {
		if s.Lifetime == lt {
			out = append(out, s)
		}
	}
	return out
}

func lastByGoType(services []plan.Service, goType string) plan.Service {
	var last plan.Service
	for _, s := range services {
		if s.GoType == goType {
			last = s
		}
	}
	return last
}

func servicesByGoType(services []plan.Service, goType string) []plan.Service {
	var out []plan.Service
	for _, s := range services {
		if s.GoType == goType {
			out = append(out, s)
		}
	}
	return out
}

// emitHeader writes the two header lines and the package clause. The first
// line is matched byte for byte by the generator to recognize its own previous
// output, so the version goes on a line of its own.
func emitHeader(buf *emitter, pkgName, generatorVersion string) {
	buf.printf("// Code generated by godi-gen; DO NOT EDIT.\n")
	// The blank line keeps these comments out of the package documentation.
	buf.printf("// godi-gen version: %s\n\n", generatorVersion)
	buf.printf("package %s\n\n", pkgName)
}

// emitImports writes the import block. "reflect" and the host godi package are
// always required (seven-method contract uses reflect.Type and godi.Provider /
// godi.Scope); userImports carries service-package paths — a plain path, or
// "alias path" (space-separated) when the generator renamed a package whose
// declared name clashes with another import (two service packages both named
// options). Paths are deduped and service packages sorted for stable output.
func emitImports(buf *emitter, userImports []string, disposables, hasAsync bool) {
	uniq := make(map[string]struct{}, len(userImports)+3)
	uniq["reflect"] = struct{}{}
	uniq["github.com/gonewx/godi"] = struct{}{}
	if disposables {
		uniq["github.com/gonewx/godi/runtime"] = struct{}{}
	}
	type userImport struct {
		alias string // "" for a plain import
		path  string
	}
	sorted := make([]userImport, 0, len(userImports))
	for _, p := range userImports {
		if p == "" {
			continue
		}
		imp := userImport{path: p}
		if i := strings.IndexByte(p, ' '); i >= 0 {
			imp.alias, imp.path = p[:i], p[i+1:]
		}
		if _, seen := uniq[imp.path]; seen {
			continue
		}
		uniq[imp.path] = struct{}{}
		sorted = append(sorted, imp)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].path < sorted[j].path })

	buf.printf("import (\n")
	if hasAsync {
		buf.printf("\t\"context\"\n")
	}
	buf.printf("\t\"reflect\"\n\n")
	buf.printf("\t\"github.com/gonewx/godi\"\n")
	if disposables {
		buf.printf("\t\"github.com/gonewx/godi/runtime\"\n")
	}
	for _, imp := range sorted {
		if imp.alias != "" {
			buf.printf("\t%s %q\n", imp.alias, imp.path)
			continue
		}
		buf.printf("\t%q\n", imp.path)
	}
	buf.printf(")\n\n")
}

func emitRootStruct(buf *emitter, singletons, scoped []plan.Service, disposables bool, keyedSingletons, keyedScoped []plan.Service) {
	buf.printf("// Root is the generated singleton container: every singleton is one of its fields.\n")
	buf.printf("type Root struct {\n")
	// Each singleton and root-level scoped service carries a construction state
	// next to its field (see emitLazyAccessor): 0 not built, 1 being built,
	// 2 built.
	for _, s := range singletons {
		buf.printf("\tf_%s %s\n", sanitizeFieldName(s.Name), s.GoType)
		if s.Input {
			continue // set by NewRoot, never built
		}
		buf.printf("\tst_%s uint8\n", sanitizeFieldName(s.Name))
	}
	for _, s := range concatServices(scoped, keyedSingletons, keyedScoped) {
		buf.printf("\tf_%s %s\n", sanitizeFieldName(s.Name), s.GoType)
		buf.printf("\tst_%s uint8\n", sanitizeFieldName(s.Name))
	}
	// `guard` (the shared godi.CloseGuard) is declared UNCONDITIONALLY so
	// resolve-after-dispose is identical across both providers (AD-16): even a
	// container with nothing to release must reject post-Close resolution,
	// matching the runtime oracle. `disp` exists only when there is something to
	// release.
	if disposables {
		buf.printf("\tdisp *runtime.Disposer\n")
	}
	buf.printf("\tguard godi.CloseGuard\n")
	// The innermost singleton whose construction failed, for NewRoot's error.
	buf.printf("\tfailed string\n")
	buf.printf("}\n\n")
}

// emitProviderAssertion writes the compile-time proof that *Root satisfies
// godi.Provider. Drift in the contract (a renamed or missing method) fails
// here at build time rather than at first resolve (AD-16).
func emitProviderAssertion(buf *emitter) {
	buf.printf("var _ godi.Provider = (*Root)(nil)\n\n")
}

// emitNewRoot writes NewRoot. It triggers every singleton accessor — unkeyed in
// registration order, then keyed in registration order. Scoped services, root
// level included, are built on first resolution by their own accessors, so
// NewRoot builds none. Any panic while building (a factory resolving an
// unregistered service, a cycle through form-B factories, a constructor error)
// is recovered: tracked disposables are released and the panic is returned as
// godi.ServiceBuildError, naming the singleton that failed.
func emitNewRoot(buf *emitter, singletons, keyedSingletons []plan.Service, disposables bool) {
	buf.printf("// NewRoot builds every singleton. A panic during construction is returned as\n")
	buf.printf("// an error after tracked disposables are released.\n")
	if slices.ContainsFunc(singletons, func(s plan.Service) bool { return s.Input }) {
		buf.printf("//\n// The arguments stay the caller's: closing the container does not close them.\n")
	}
	inputs, params := inputParams(singletons)
	decls := make([]string, len(inputs))
	for i, s := range inputs {
		decls[i] = params[i] + " " + s.GoType
	}
	buf.printf("func NewRoot(%s) (root *Root, err error) {\n", strings.Join(decls, ", "))
	for i, s := range inputs {
		if s.Nilable {
			buf.printf("\tif %s == nil {\n", params[i])
			buf.printf("\t\treturn nil, godi.NilInputError(%q)\n", s.GoType)
			buf.printf("\t}\n")
		}
	}
	buf.printf("\tr := &Root{}\n")
	for i, s := range inputs {
		buf.printf("\tr.f_%s = %s\n", sanitizeFieldName(s.Name), params[i])
	}
	if disposables {
		buf.printf("\tr.disp = runtime.NewDisposer()\n")
	}
	buf.printf("\tdefer func() {\n")
	buf.printf("\t\tif rec := recover(); rec != nil {\n")
	if disposables {
		buf.printf("\t\t\t_ = r.disp.Discard()\n")
	}
	buf.printf("\t\t\troot, err = nil, godi.ServiceBuildError(r.failed, rec)\n")
	buf.printf("\t\t}\n")
	buf.printf("\t}()\n")

	for _, s := range concatServices(singletons, keyedSingletons) {
		if s.Input {
			continue
		}
		buf.printf("\tr.get_%s()\n", sanitizeFieldName(s.Name))
	}

	buf.printf("\treturn r, nil\n")
	buf.printf("}\n\n")
}

// inputParams returns the inputs among singletons and the name of NewRoot's
// parameter for each: the service's name in lower camel case, numbered when it
// repeats or is taken by something the body of NewRoot refers to.
func inputParams(singletons []plan.Service) (inputs []plan.Service, names []string) {
	used := map[string]bool{"r": true, "rec": true, "root": true, "err": true, "godi": true, "runtime": true}
	for _, s := range singletons {
		if !s.Input {
			continue
		}
		base := lowerCamel(strings.TrimPrefix(sanitizeFieldName(s.Name), "Ptr_"))
		name := base
		for i := 2; used[name] || token.IsKeyword(name) || types.Universe.Lookup(name) != nil; i++ {
			name = fmt.Sprintf("%s%d", base, i)
		}
		used[name] = true
		inputs, names = append(inputs, s), append(names, name)
	}
	return inputs, names
}

// lowerCamel lowers the leading word of an exported identifier, treating an
// initialism as one word: ServerConfig → serverConfig, HTTPClient → httpClient.
func lowerCamel(s string) string {
	runes := []rune(s)
	for i := range runes {
		startsNextWord := i > 0 && i+1 < len(runes) && unicode.IsLower(runes[i+1])
		if !unicode.IsUpper(runes[i]) || startsNextWord {
			break
		}
		runes[i] = unicode.ToLower(runes[i])
	}
	return string(runes)
}

// emitLazyAccessor writes the accessor that builds service s on first access and
// caches it in recv's f_<N> field. The st_<N> state (0 not built, 1 being built,
// 2 built) turns re-entry during construction — a cycle the generator could not
// see, typically through form-B factories — into a godi.CircularDependencyError
// panic, and is reset to 0 if construction panics so the state never claims a
// half-built instance. recv/recvType name the receiver that owns the field;
// depCtx is the receiver context dependency expressions are rendered in (see
// singleDepExpr). A constructor error panics: NewRoot recovers it for a
// singleton; for a scoped service it reaches the resolution site. A singleton
// accessor also records its name in Root's failed field when construction
// panics. Deferred calls run innermost first, so the first one to record is the
// service that failed rather than the one that asked for it; a success clears
// the record, because the factory recovered from its dependency's failure.
func emitLazyAccessor(buf *emitter, recv, recvType string, s plan.Service, depCtx string, reg *plan.Registry) {
	n := sanitizeFieldName(s.Name)
	recordsFailure := s.Lifetime == plan.Singleton
	buf.printf("func (%s %s) get_%s() %s {\n", recv, recvType, n, s.GoType)
	if s.Input {
		buf.printf("\treturn %s.f_%s\n}\n\n", recv, n)
		return
	}
	buf.printf("\tif %s.st_%s == 2 {\n", recv, n)
	buf.printf("\t\treturn %s.f_%s\n", recv, n)
	buf.printf("\t}\n")
	buf.printf("\tif %s.st_%s == 1 {\n", recv, n)
	buf.printf("\t\tpanic(godi.CircularDependencyError(%q))\n", s.Name)
	buf.printf("\t}\n")
	buf.printf("\t%s.st_%s = 1\n", recv, n)
	buf.printf("\tdefer func() {\n")
	buf.printf("\t\tif %s.st_%s != 2 {\n", recv, n)
	buf.printf("\t\t\t%s.st_%s = 0\n", recv, n)
	if recordsFailure {
		buf.printf("\t\t\tif %s.failed == \"\" {\n", recv)
		buf.printf("\t\t\t\t%s.failed = %q\n", recv, s.Name)
		buf.printf("\t\t\t}\n")
	}
	buf.printf("\t\t}\n")
	buf.printf("\t}()\n")
	switch {
	case s.FactoryExpr != "":
		buf.printf("\tv := (%s)(%s)\n", s.FactoryExpr, recv)
	case s.CtorErr:
		args := ctorDepArgs(buf, s, depCtx, reg, "panic(err)")
		buf.printf("\tv, err := %s(%s)\n", s.Ctor, args)
		buf.printf("\tif err != nil {\n")
		buf.printf("\t\tpanic(err)\n")
		buf.printf("\t}\n")
	default:
		args := ctorDepArgs(buf, s, depCtx, reg, "panic(err)")
		buf.printf("\tv := %s(%s)\n", s.Ctor, args)
	}
	buf.printf("\t%s.f_%s = v\n", recv, n)
	emitTrack(buf, recv, "v", s)
	buf.printf("\t%s.st_%s = 2\n", recv, n)
	if recordsFailure {
		buf.printf("\t%s.failed = \"\"\n", recv)
	}
	buf.printf("\treturn v\n")
	buf.printf("}\n\n")
}

// ctorDepArgs renders a constructor's arguments in receiver context ctx, for a
// lazy accessor and a transient's New<N>() alike. A transient dependency whose
// constructor returns an error is first bound to a temporary named after its
// argument position — d<i>, or d<i>_<j> for element j of a slice argument, so
// the same dependency taken twice gets two temporaries — and its error is
// handled by errAction ("panic(err)" or "return nil, err").
func ctorDepArgs(buf *emitter, svc plan.Service, ctx string, reg *plan.Registry, errAction string) string {
	errTemp := func(name string, s plan.Service) string {
		buf.printf("\t%s, err := %s.%s()\n", name, ctx, transientMethod(s))
		buf.printf("\tif err != nil {\n")
		buf.printf("\t\t%s\n", errAction)
		buf.printf("\t}\n")
		return name
	}
	parts := make([]string, len(svc.Deps))
	for i, d := range svc.Deps {
		if d == plan.EmptyList {
			parts[i] = "nil"
			continue
		}
		if strings.HasPrefix(d, "[]") {
			services := reg.ServicesByGoType(d[2:])
			elems := make([]string, len(services))
			for j, s := range services {
				if s.Lifetime == plan.Transient && s.CtorErr {
					elems[j] = errTemp(fmt.Sprintf("d%d_%d", i, j), s)
					continue
				}
				elems[j] = singleDepExpr(s.Name, ctx, reg)
			}
			parts[i] = d + "{" + strings.Join(elems, ", ") + "}"
			continue
		}
		if s, ok := reg.Lookup(d); ok && s.Lifetime == plan.Transient && s.CtorErr {
			parts[i] = errTemp(fmt.Sprintf("d%d", i), s)
			continue
		}
		parts[i] = singleDepExpr(d, ctx, reg)
	}
	if svc.Variadic {
		parts[len(parts)-1] += "..."
	}
	return strings.Join(parts, ", ")
}

// singletonGet returns the expression that reads singleton s from receiver
// context recv: r.get_<N>() on Root, <recv>.root.get_<N>() on a scope.
func singletonGet(recv string, s plan.Service) string {
	if recv == "r" {
		return "r.get_" + sanitizeFieldName(s.Name) + "()"
	}
	return recv + ".root.get_" + sanitizeFieldName(s.Name) + "()"
}

// serviceExpr returns the expression that resolves service s in receiver
// context recv: a singleton through Root's accessor (singletonGet), a scoped
// service through recv's own accessor (Root is the root scope), a transient by
// calling recv.New<N>(). An error-returning transient's New<N> yields two
// values, so callers bind it to a temporary first.
func serviceExpr(recv string, s plan.Service) string {
	switch s.Lifetime {
	case plan.Singleton:
		return singletonGet(recv, s)
	case plan.Scoped:
		return recv + ".get_" + sanitizeFieldName(s.Name) + "()"
	default:
		return recv + "." + transientMethod(s) + "()"
	}
}

// transientMethod names the method that builds transient s: New<N>, or the
// unexported new<N> when the name depends on source position (plan.Service.Positional).
func transientMethod(s plan.Service) string {
	if s.Positional {
		return "new" + sanitizeFieldName(s.Name)
	}
	return "New" + sanitizeFieldName(s.Name)
}

// tracksDisposal reports whether instances of s are handed to the disposer. A
// form-A service is tracked only when its impl is statically known to be
// disposable; a form-B (FactoryExpr) product's type is unknown at generation
// time, so it is always tracked and TrackAny decides at run time — mirroring
// the runtime provider, which asserts every instance.
func tracksDisposal(s plan.Service) bool {
	return s.Disposable || s.AsyncDisposable || s.FactoryExpr != ""
}

// emitTrack writes `recv.disp.TrackAny(expr)` for a tracked service (see
// tracksDisposal); nothing is written otherwise. TrackAny dispatches on the
// dynamic type (io.Closer → Track, else godi.AsyncDisposable → TrackAsync), so
// the emitted call needs no type assertion and the container never imports io.
func emitTrack(buf *emitter, recv, expr string, s plan.Service) {
	if tracksDisposal(s) {
		buf.printf("\t%s.disp.TrackAny(%s)\n", recv, expr)
	}
}

func singleDepExpr(dep, recv string, reg *plan.Registry) string {
	s, ok := reg.Lookup(dep)
	if !ok {
		return recv + ".f_" + dep
	}
	return serviceExpr(recv, s)
}

// emitTransientMethods writes New<N>() for every transient, keyed or not (<N>
// is the sanitized service name). An error-returning constructor makes the
// method return (T, error); resolution sites bind and panic on that error. Every
// method starts with the closed guard: New<N>() is exported, and an instance
// built after Close would be tracked by a disposer that has already run.
func emitTransientMethods(buf *emitter, transients []plan.Service, recv, typeName string, reg *plan.Registry) {
	for _, s := range transients {
		method := transientMethod(s)
		disp := tracksDisposal(s)
		if s.FactoryExpr != "" {
			// A form-B product is always tracked (tracksDisposal).
			buf.printf("func (%s %s) %s() %s {\n", recv, typeName, method, s.GoType)
			emitClosedGuard(buf, recv)
			buf.printf("\tv := (%s)(%s)\n", s.FactoryExpr, recv)
			emitTrack(buf, recv, "v", s)
			buf.printf("\treturn v\n")
			buf.printf("}\n\n")
		} else if s.CtorErr {
			buf.printf("func (%s %s) %s() (%s, error) {\n", recv, typeName, method, s.GoType)
			emitClosedGuard(buf, recv)
			args := ctorDepArgs(buf, s, recv, reg, "return nil, err")
			if disp {
				buf.printf("\tv, err := %s(%s)\n", s.Ctor, args)
				buf.printf("\tif err != nil {\n")
				buf.printf("\t\treturn nil, err\n")
				buf.printf("\t}\n")
				emitTrack(buf, recv, "v", s)
				buf.printf("\treturn v, nil\n")
			} else {
				buf.printf("\treturn %s(%s)\n", s.Ctor, args)
			}
			buf.printf("}\n\n")
		} else {
			buf.printf("func (%s %s) %s() %s {\n", recv, typeName, method, s.GoType)
			emitClosedGuard(buf, recv)
			args := ctorDepArgs(buf, s, recv, reg, "panic(err)")
			if disp {
				buf.printf("\tv := %s(%s)\n", s.Ctor, args)
				emitTrack(buf, recv, "v", s)
				buf.printf("\treturn v\n")
			} else {
				buf.printf("\treturn %s(%s)\n", s.Ctor, args)
			}
			buf.printf("}\n\n")
		}
	}
}

// emitGetServiceLifetimes writes GetService that dispatches by type (D-5).
// services is in registration order; same-GoType multi-registrations are
// deduped to one case returning the LAST registration whatever its lifetime
// (last-wins, D-3; mixed lifetimes resolve as in dotnet, eval fix A4).
func emitGetServiceLifetimes(buf *emitter, services []plan.Service) {
	buf.printf("// GetService dispatches by reflect.Type; construction uses no reflection.\n")
	buf.printf("func (r *Root) GetService(t reflect.Type) any {\n")
	emitClosedGuard(buf, "r")
	emitLastByGoTypeSwitch(buf, services, "r")
	buf.printf("\treturn nil\n")
	buf.printf("}\n\n")
}

// emitLastByGoTypeSwitch writes the GetService type switch for receiver recv:
// one case per distinct GoType in first-registration order, returning that
// type's last registration in services (registration order).
func emitLastByGoTypeSwitch(buf *emitter, services []plan.Service, recv string) {
	if len(services) == 0 {
		return
	}
	buf.openTypeSwitch()
	for _, goType := range distinctGoTypes(services) {
		buf.typeCase(goType)
		emitServiceReturn(buf, lastByGoType(services, goType), recv, "\t")
	}
	buf.printf("\t}\n")
}

// emitGetServiceSingletonsOnly preserves the legacy singleton-only emit shape.
func emitGetServiceSingletonsOnly(buf *emitter, singletons []plan.Service, disposables bool) {
	buf.printf("// GetService dispatches by reflect.Type; construction uses no reflection.\n")
	buf.printf("func (r *Root) GetService(t reflect.Type) any {\n")
	emitClosedGuard(buf, "r")
	if len(singletons) > 0 {
		seen := make(map[string]struct{})
		buf.openTypeSwitch()
		for _, s := range singletons {
			if _, dup := seen[s.GoType]; dup {
				continue
			}
			seen[s.GoType] = struct{}{}
			last := lastByGoType(singletons, s.GoType)
			buf.typeCase(s.GoType)
			buf.printf("\t\treturn %s\n", singletonGet("r", last))
		}
		buf.printf("\t}\n")
	}
	buf.printf("\treturn nil\n")
	buf.printf("}\n\n")
}

func emitIsServiceLifetimes(buf *emitter, services []plan.Service) {
	buf.printf("func (r *Root) IsService(t reflect.Type) bool {\n")
	if len(services) > 0 {
		seen := make(map[string]struct{})
		buf.openTypeSwitch()
		for _, s := range services {
			if _, dup := seen[s.GoType]; dup {
				continue
			}
			seen[s.GoType] = struct{}{}
			buf.typeCase(s.GoType)
			buf.printf("\t\treturn true\n")
		}
		buf.printf("\t}\n")
	}
	buf.printf("\treturn false\n")
	buf.printf("}\n\n")
}

func emitIsServiceSingletonsOnly(buf *emitter, singletons []plan.Service) {
	buf.printf("func (r *Root) IsService(t reflect.Type) bool {\n")
	if len(singletons) > 0 {
		seen := make(map[string]struct{})
		buf.openTypeSwitch()
		for _, s := range singletons {
			if _, dup := seen[s.GoType]; dup {
				continue
			}
			seen[s.GoType] = struct{}{}
			buf.typeCase(s.GoType)
			buf.printf("\t\treturn true\n")
		}
		buf.printf("\t}\n")
	}
	buf.printf("\treturn false\n")
	buf.printf("}\n\n")
}

// emitIsKeyedService writes the Root IsKeyedService (AD-16 face revised 6→7 in
// Story 3.4). It is a PURE QUERY counterpart of IsService: nil key routes to the
// unkeyed IsService, AnyKey returns false (NOT a panic — the deliberate contrast
// with GetKeyedService(AnyKey), Story 3.4 D-3), and a concrete (type, key) hit
// returns true. It is emitted UNCONDITIONALLY (D-6): IsKeyedService is part of the
// Provider contract, so EVERY generated container — including unkeyed ones — must
// implement it; with no keyed registration the type switch body is empty and only
// the nil/AnyKey/false routing remains. The type+key switch reuses the same
// keyedServicesByGoType / distinctKeys grouping as emitGetKeyedServiceFull so the
// two methods agree on which (type, key) pairs exist.
func emitIsKeyedService(buf *emitter, allKeyed []plan.Service) {
	buf.printf("func (r *Root) IsKeyedService(t reflect.Type, key any) bool {\n")
	buf.printf("\tif key == nil {\n")
	buf.printf("\t\treturn r.IsService(t)\n")
	buf.printf("\t}\n")
	buf.printf("\tif key == godi.AnyKey {\n")
	buf.printf("\t\treturn false\n")
	buf.printf("\t}\n")

	if len(allKeyed) > 0 {
		goTypes := distinctGoTypes(allKeyed)
		buf.openTypeSwitch()
		for _, goType := range goTypes {
			buf.typeCase(goType)
			buf.printf("\t\tswitch key {\n")
			group := keyedServicesByGoType(allKeyed, goType)
			keys := distinctKeys(group)
			for _, key := range keys {
				buf.printf("\t\tcase %s:\n", key)
				buf.printf("\t\t\treturn true\n")
			}
			buf.printf("\t\t}\n")
		}
		buf.printf("\t}\n")
	}

	buf.printf("\treturn false\n")
	buf.printf("}\n\n")
}

// emitScopeIsKeyedService writes the scope IsKeyedService delegate (root holds the
// keyed registry; the scope only adds scoped-instance storage, so the query
// delegates, mirroring emitScopeIsService).
func emitScopeIsKeyedService(buf *emitter) {
	buf.printf("func (s *RootScope) IsKeyedService(t reflect.Type, key any) bool {\n")
	buf.printf("\treturn s.root.IsKeyedService(t, key)\n")
	buf.printf("}\n\n")
}

// emitGetKeyedService is no longer used — replaced by emitGetKeyedServiceFull.
// Kept as a compile-time assertion that the old signature was emitGetKeyedService(*bytes.Buffer).

// emitGetKeyedServicesRoot is no longer used — replaced by emitGetKeyedServicesRootFull.

func emitCollectionReturn(buf *emitter, group []plan.Service, recv string) {
	hasErrTransient := false
	for _, s := range group {
		if s.Lifetime == plan.Transient && s.CtorErr {
			hasErrTransient = true
			break
		}
	}
	if hasErrTransient {
		for i, s := range group {
			if s.Lifetime == plan.Transient && s.CtorErr {
				buf.printf("\t\tv%d, err := %s\n", i, serviceExpr(recv, s))
				buf.printf("\t\tif err != nil {\n")
				buf.printf("\t\t\tpanic(err)\n")
				buf.printf("\t\t}\n")
			}
		}
		buf.printf("\t\treturn []any{")
		for i, s := range group {
			if i > 0 {
				buf.printf(", ")
			}
			if s.Lifetime == plan.Transient && s.CtorErr {
				buf.printf("v%d", i)
			} else {
				buf.printf("%s", serviceExpr(recv, s))
			}
		}
		buf.printf("}\n")
	} else {
		buf.printf("\t\treturn []any{")
		for i, s := range group {
			if i > 0 {
				buf.printf(", ")
			}
			buf.printf("%s", serviceExpr(recv, s))
		}
		buf.printf("}\n")
	}
}

// emitCreateScope writes Root.CreateScope. A scope builds its scoped services
// on first resolution (see emitLazyAccessor), so creating one only allocates
// the scope and its disposer.
func emitCreateScope(buf *emitter, hasLifetimes bool, disposables bool) {
	emitScopeConstructors(buf, "r", buf.rename("*Root"), "r", hasLifetimes && disposables)
}

// emitScopeConstructors writes NewScope and CreateScope on recv. NewScope returns
// the concrete type, whose typed accessors other packages can then use;
// CreateScope is the godi.Provider method, bound to return the interface.
func emitScopeConstructors(buf *emitter, recv, recvType, root string, disposables bool) {
	buf.printf("// NewScope opens a child scope. Unlike CreateScope it returns the concrete type,\n")
	buf.printf("// which has the typed accessors.\n")
	buf.printf("func (%s %s) NewScope() *RootScope {\n", recv, recvType)
	emitClosedGuard(buf, recv)
	emitNewScope(buf, root, disposables)
	buf.printf("}\n\n")
	buf.printf("// CreateScope is NewScope for callers that only know godi.Provider.\n")
	buf.printf("func (%s %s) CreateScope() godi.Scope { return %s.NewScope() }\n\n", recv, recvType, recv)
}

// emitNewScope writes the statement that returns a fresh scope over root
// expression root, with its own disposer when disposables is set.
func emitNewScope(buf *emitter, root string, disposables bool) {
	if disposables {
		buf.printf("\treturn &RootScope{root: %s, disp: runtime.NewDisposer()}\n", root)
		return
	}
	buf.printf("\treturn &RootScope{root: %s}\n", root)
}

// emitClosedGuard writes the resolve-after-dispose guard at the top of a
// resolution or scope-creation method. It is emitted UNCONDITIONALLY: every
// generated container carries a `guard godi.CloseGuard` and Close closes it, so
// a closed container rejects resolution EXACTLY like the runtime oracle does —
// whose guard is also unconditional (AD-16: resolve-after-dispose identical
// across providers, regardless of whether the container tracks any disposable).
// A container with nothing to release still has a logical closed state to
// guard. For root recv "r" the guard is `if r.guard.Closed()`; for a scope a
// closed ROOT also invalidates the live scope, so the guard is
// `if s.guard.Closed() || s.root.guard.Closed()` (SPCT-12..15). Both providers panic with godi.ProviderClosedError().
func emitClosedGuard(buf *emitter, recv string) {
	if recv == "s" {
		buf.printf("\tif s.guard.Closed() || s.root.guard.Closed() {\n")
	} else {
		buf.printf("\tif %s.guard.Closed() {\n", recv)
	}
	buf.printf("\t\tpanic(godi.ProviderClosedError())\n")
	buf.printf("\t}\n")
}

// emitClose writes Root.Close through the shared godi.CloseGuard, matching the
// runtime oracle (AD-16): the first call marks the guard closed, runs the
// release and caches its error; any later, concurrent or re-entrant call returns
// the cached error (NOT a swallowed nil, F4) without releasing again or
// blocking. When there is nothing to release, Close still closes the guard so
// resolve-after-dispose trips, and its release returns nil.
func emitClose(buf *emitter, disposables, hasAsync bool) {
	buf.printf("func (r *Root) Close() error {\n")
	emitGuardClose(buf, "r", disposables, "CloseAll()")
	buf.printf("}\n\n")

	// CloseAsync (structural opt-in godi.AsyncDisposable, D-2) is emitted only
	// when async-disposable or form-B services exist (D-8). It SHARES Root's guard with
	// Close (first-caller-wins, D-6): whichever runs first releases and caches
	// its error; the other returns the cached err.
	if hasAsync {
		buf.printf("func (r *Root) CloseAsync(ctx context.Context) error {\n")
		emitGuardClose(buf, "r", disposables, "CloseAllAsync(ctx)")
		buf.printf("}\n\n")
	}
}

// emitGuardClose writes the body of a Close or CloseAsync method on recv: the
// guard runs recv.disp.<closeCall> once, or a nil release when the container
// has no disposer.
func emitGuardClose(buf *emitter, recv string, disposables bool, closeCall string) {
	if disposables {
		buf.printf("\treturn %s.guard.Close(func() error { return %s.disp.%s })\n", recv, recv, closeCall)
		return
	}
	buf.printf("\treturn %s.guard.Close(func() error { return nil })\n", recv)
}

func emitScope(buf *emitter, singletons, scoped, transients []plan.Service, reg *plan.Registry, hasLifetimes bool, disposables, hasAsync bool, keyedScoped, keyedTransients []plan.Service) {
	if !hasLifetimes {
		emitScopeLegacy(buf)
		emitTypedAccessors(buf, singletons, nil, "s", buf.rename("*RootScope"))
		emitGenericGetMethods(buf, "s", buf.rename("*RootScope"))
		return
	}
	emitScopeStruct(buf, scoped, disposables, keyedScoped)
	emitScopeAssertion(buf)
	emitScopeGetService(buf, reg.Services())
	emitScopeIsService(buf, reg.Services())
	emitScopeIsKeyedService(buf)
	emitScopeGetKeyedServiceFull(buf, reg.KeyedServices())
	emitScopeGetKeyedServicesFull(buf, reg, reg.Services(), reg.KeyedServices())
	emitScopeCreateScope(buf, disposables)
	emitScopeClose(buf, disposables, hasAsync)
	for _, svc := range concatServices(scoped, keyedScoped) {
		emitLazyAccessor(buf, "s", buf.rename("*RootScope"), svc, "s", reg)
	}
	emitTransientMethods(buf, concatServices(transients, keyedTransients), "s", buf.rename("*RootScope"), reg)
	emitTypedAccessors(buf, singletons, scoped, "s", buf.rename("*RootScope"))
	emitGenericGetMethods(buf, "s", buf.rename("*RootScope"))
}

func emitScopeLegacy(buf *emitter) {
	buf.printf("// RootScope is a child scope of Root: scoped services have one instance in each.\n")
	buf.printf("type RootScope struct {\n")
	buf.printf("\troot  *Root\n")
	buf.printf("\tguard godi.CloseGuard\n")
	buf.printf("}\n\n")
	buf.printf("var _ godi.Scope = (*RootScope)(nil)\n\n")
	buf.printf("func (s *RootScope) GetService(t reflect.Type) any {\n")
	emitClosedGuard(buf, "s")
	buf.printf("\treturn s.root.GetService(t)\n")
	buf.printf("}\n\n")
	buf.printf("func (s *RootScope) IsService(t reflect.Type) bool { return s.root.IsService(t) }\n\n")
	buf.printf("func (s *RootScope) IsKeyedService(t reflect.Type, key any) bool {\n")
	buf.printf("\treturn s.root.IsKeyedService(t, key)\n")
	buf.printf("}\n\n")
	buf.printf("func (s *RootScope) GetKeyedService(t reflect.Type, key any) any {\n")
	emitClosedGuard(buf, "s")
	buf.printf("\treturn s.root.GetKeyedService(t, key)\n")
	buf.printf("}\n\n")
	buf.printf("func (s *RootScope) GetKeyedServices(t reflect.Type, key any) []any {\n")
	emitClosedGuard(buf, "s")
	buf.printf("\treturn s.root.GetKeyedServices(t, key)\n")
	buf.printf("}\n\n")
	emitScopeConstructors(buf, "s", buf.rename("*RootScope"), "s.root", false)
	buf.printf("func (s *RootScope) Close() error {\n")
	emitGuardClose(buf, "s", false, "")
	buf.printf("}\n\n")
}

func emitScopeStruct(buf *emitter, scoped []plan.Service, disposables bool, keyedScoped []plan.Service) {
	buf.printf("// RootScope is a child scope of Root: scoped services have one instance in each.\n")
	buf.printf("type RootScope struct {\n")
	buf.printf("\troot *Root\n")
	// Each scoped service carries a construction state next to its field (see
	// emitLazyAccessor).
	for _, s := range concatServices(scoped, keyedScoped) {
		buf.printf("\tf_%s %s\n", sanitizeFieldName(s.Name), s.GoType)
		buf.printf("\tst_%s uint8\n", sanitizeFieldName(s.Name))
	}
	// `guard` is declared UNCONDITIONALLY (see emitRootStruct): a closed scope
	// must reject resolution even with nothing to release, so resolve-after-dispose
	// matches the runtime oracle (AD-16). `disp` exists only when there is
	// something to release.
	if disposables {
		buf.printf("\tdisp *runtime.Disposer\n")
	}
	buf.printf("\tguard godi.CloseGuard\n")
	buf.printf("}\n\n")
}

func emitScopeAssertion(buf *emitter) {
	buf.printf("var _ godi.Scope = (*RootScope)(nil)\n\n")
}

// emitScopeGetService is emitGetServiceLifetimes for the scope receiver.
func emitScopeGetService(buf *emitter, services []plan.Service) {
	buf.printf("func (s *RootScope) GetService(t reflect.Type) any {\n")
	emitClosedGuard(buf, "s")
	emitLastByGoTypeSwitch(buf, services, "s")
	buf.printf("\treturn nil\n")
	buf.printf("}\n\n")
}

func emitScopeIsService(buf *emitter, all []plan.Service) {
	buf.printf("func (s *RootScope) IsService(t reflect.Type) bool {\n")
	if len(all) > 0 {
		seen := make(map[string]struct{})
		buf.openTypeSwitch()
		for _, svc := range all {
			if _, dup := seen[svc.GoType]; dup {
				continue
			}
			seen[svc.GoType] = struct{}{}
			buf.typeCase(svc.GoType)
			buf.printf("\t\treturn true\n")
		}
		buf.printf("\t}\n")
	}
	buf.printf("\treturn false\n")
	buf.printf("}\n\n")
}

func emitScopeGetKeyedServiceFull(buf *emitter, allKeyed []plan.Service) {
	buf.printf("func (s *RootScope) GetKeyedService(t reflect.Type, key any) any {\n")
	emitClosedGuard(buf, "s")
	buf.printf("\tif key == nil {\n")
	buf.printf("\t\treturn s.GetService(t)\n")
	buf.printf("\t}\n")
	emitAnyKeySingleGuard(buf)

	if len(allKeyed) > 0 {
		goTypes := distinctGoTypes(allKeyed)
		buf.openTypeSwitch()
		for _, goType := range goTypes {
			buf.typeCase(goType)
			buf.printf("\t\tswitch key {\n")
			group := keyedServicesByGoType(allKeyed, goType)
			keys := distinctKeys(group)
			for _, key := range keys {
				matches := keyedServicesByKey(group, key)
				last := matches[len(matches)-1]
				buf.printf("\t\tcase %s:\n", key)
				emitKeyedServiceReturn(buf, last, "s")
			}
			buf.printf("\t\t}\n")
		}
		buf.printf("\t}\n")
	}

	buf.printf("\treturn nil\n")
	buf.printf("}\n\n")
}

func emitScopeGetKeyedServicesFull(buf *emitter, reg *plan.Registry, unkeyedAll, allKeyed []plan.Service) {

	buf.printf("func (s *RootScope) GetKeyedServices(t reflect.Type, key any) []any {\n")
	emitClosedGuard(buf, "s")

	if len(allKeyed) == 0 {
		buf.printf("\tif key != nil {\n")
		buf.printf("\t\treturn nil\n")
		buf.printf("\t}\n")
		if len(unkeyedAll) > 0 {
			seen := make(map[string]struct{})
			buf.openTypeSwitch()
			for _, sv := range unkeyedAll {
				if _, dup := seen[sv.GoType]; dup {
					continue
				}
				seen[sv.GoType] = struct{}{}
				group := servicesByGoType(unkeyedAll, sv.GoType)
				buf.typeCase(sv.GoType)
				emitCollectionReturn(buf, group, "s")
			}
			buf.printf("\t}\n")
		}
		buf.printf("\treturn nil\n")
		buf.printf("}\n\n")
		return
	}

	buf.printf("\tif key == nil {\n")
	if len(unkeyedAll) > 0 {
		seen := make(map[string]struct{})
		buf.printf("\t\tswitch t {\n")
		for _, sv := range unkeyedAll {
			if _, dup := seen[sv.GoType]; dup {
				continue
			}
			seen[sv.GoType] = struct{}{}
			group := servicesByGoType(unkeyedAll, sv.GoType)
			buf.printf("\t\tcase reflect.TypeFor[%s]():\n", sv.GoType)
			emitCollectionReturnIndented(buf, group, "s", "\t\t")
		}
		buf.printf("\t\t}\n")
	}
	buf.printf("\t\treturn nil\n")
	buf.printf("\t}\n")

	emitAnyKeyQueryBranch(buf, reg, "s")

	goTypes := distinctGoTypes(allKeyed)
	buf.openTypeSwitch()
	for _, goType := range goTypes {
		buf.typeCase(goType)
		buf.printf("\t\tswitch key {\n")
		group := keyedServicesByGoType(allKeyed, goType)
		keys := distinctKeys(group)
		for _, key := range keys {
			matches := keyedServicesByKey(group, key)
			buf.printf("\t\tcase %s:\n", key)
			emitKeyedCollectionReturn(buf, matches, "s")
		}
		buf.printf("\t\t}\n")
	}
	buf.printf("\t}\n")

	buf.printf("\treturn nil\n")
	buf.printf("}\n\n")
}

// emitScopeCreateScope writes scope.CreateScope: a nested scope over the same
// Root, allocated without building anything (see emitCreateScope).
func emitScopeCreateScope(buf *emitter, disposables bool) {
	emitScopeConstructors(buf, "s", buf.rename("*RootScope"), "s.root", disposables)
}

// emitScopeClose writes scope.Close, idempotent and matching the runtime oracle
// (AD-16). Like Root.Close it goes through the scope's godi.CloseGuard, so a
// later call returns the cached error (not nil) when there are disposables; when
// there is nothing to release Close still closes the guard so
// resolve-after-dispose trips.
func emitScopeClose(buf *emitter, disposables, hasAsync bool) {
	buf.printf("func (s *RootScope) Close() error {\n")
	emitGuardClose(buf, "s", disposables, "CloseAll()")
	buf.printf("}\n\n")
	// scope.CloseAsync mirrors Root.CloseAsync (D-6 shared guard, D-2 structural
	// opt-in), emitted only when async-disposable or form-B services exist (D-8).
	if hasAsync {
		buf.printf("func (s *RootScope) CloseAsync(ctx context.Context) error {\n")
		emitGuardClose(buf, "s", disposables, "CloseAllAsync(ctx)")
		buf.printf("}\n\n")
	}
}

// emitTypedAccessors writes the typed accessor <Name>() of each singleton and
// scoped service on recv, except positional ones (plan.Service.Positional). Each
// first checks the closed guard like GetService does: a singleton would come
// back already released, and a scoped instance built into a closed provider
// would be tracked by a disposer that has already run.
func emitTypedAccessors(buf *emitter, singletons, scoped []plan.Service, recv, typeName string) {
	for _, s := range concatServices(singletons, scoped) {
		if s.Positional {
			continue
		}
		expr := serviceExpr(recv, s)
		buf.printf("func (%s %s) %s() %s {\n", recv, typeName, s.Name, s.GoType)
		emitClosedGuard(buf, recv)
		buf.printf("\treturn %s\n", expr)
		buf.printf("}\n\n")
	}
}

func emitGenericGetMethods(buf *emitter, recv, typeName string) {
	buf.printf("func (%s %s) Get[T any]() (T, bool) {\n", recv, typeName)
	buf.printf("\tv := %s.GetService(reflect.TypeFor[T]())\n", recv)
	buf.printf("\tif v == nil {\n\t\tvar zero T\n\t\treturn zero, false\n\t}\n")
	buf.printf("\tt, ok := v.(T)\n")
	buf.printf("\treturn t, ok\n}\n\n")

	buf.printf("func (%s %s) GetRequired[T any]() T {\n", recv, typeName)
	buf.printf("\tif v, ok := %s.Get[T](); ok {\n\t\treturn v\n\t}\n", recv)
	buf.printf("\tgodi.GetRequiredPanic[T]()\n")
	buf.printf("\tpanic(\"unreachable\")\n}\n\n")
}

func concatServices(slices ...[]plan.Service) []plan.Service {
	var total int
	for _, s := range slices {
		total += len(s)
	}
	out := make([]plan.Service, 0, total)
	for _, s := range slices {
		out = append(out, s...)
	}
	return out
}

// hasDisposables reports whether any service is tracked for release (see
// tracksDisposal: a sync or async disposable, or any form-B product). It gates
// the disp field, the runtime import, and NewDisposer.
func hasDisposables(services []plan.Service) bool {
	for _, s := range services {
		if tracksDisposal(s) {
			return true
		}
	}
	return false
}

// hasAsyncDisposables reports whether any service may need async release: an
// AsyncDisposable, or a form-B product whose type is unknown at generation time
// (it might implement godi.AsyncDisposable). It gates the emitted `context`
// import and the CloseAsync methods on Root/scope — independent of
// hasDisposables so a purely-sync form-A disposable container emits neither
// (D-8).
func hasAsyncDisposables(services []plan.Service) bool {
	for _, s := range services {
		if s.AsyncDisposable || s.FactoryExpr != "" {
			return true
		}
	}
	return false
}

// sanitizeFieldName converts a keyed service Name (e.g. "KeyedServiceOne#\"service1\"")
// into a valid Go identifier for use as a struct field suffix. It replaces
// '#', '"', and other non-ident characters with '_'.
func sanitizeFieldName(name string) string {
	var b strings.Builder
	for _, c := range name {
		if unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func emitGetKeyedServiceFull(buf *emitter, allKeyed []plan.Service) {
	buf.printf("func (r *Root) GetKeyedService(t reflect.Type, key any) any {\n")
	emitClosedGuard(buf, "r")
	buf.printf("\tif key == nil {\n")
	buf.printf("\t\treturn r.GetService(t)\n")
	buf.printf("\t}\n")
	emitAnyKeySingleGuard(buf)

	if len(allKeyed) > 0 {
		goTypes := distinctGoTypes(allKeyed)
		buf.openTypeSwitch()
		for _, goType := range goTypes {
			buf.typeCase(goType)
			buf.printf("\t\tswitch key {\n")
			group := keyedServicesByGoType(allKeyed, goType)
			keys := distinctKeys(group)
			for _, key := range keys {
				matches := keyedServicesByKey(group, key)
				last := matches[len(matches)-1]
				buf.printf("\t\tcase %s:\n", key)
				emitKeyedServiceReturn(buf, last, "r")
			}
			buf.printf("\t\t}\n")
		}
		buf.printf("\t}\n")
	}

	buf.printf("\treturn nil\n")
	buf.printf("}\n\n")
}

func emitKeyedServiceReturn(buf *emitter, s plan.Service, recv string) {
	emitServiceReturn(buf, s, recv, "\t\t")
}

// emitServiceReturn writes the single-resolve return of s in receiver context
// recv, one level deeper than indent. An error-returning transient's New<N> is
// bound first and its error panics.
func emitServiceReturn(buf *emitter, s plan.Service, recv, indent string) {
	if s.Lifetime == plan.Transient && s.CtorErr {
		buf.printf("%s\tv, err := %s\n", indent, serviceExpr(recv, s))
		buf.printf("%s\tif err != nil {\n", indent)
		buf.printf("%s\t\tpanic(err)\n", indent)
		buf.printf("%s\t}\n", indent)
		buf.printf("%s\treturn v\n", indent)
		return
	}
	buf.printf("%s\treturn %s\n", indent, serviceExpr(recv, s))
}

// emitGetKeyedServicesRootFull writes Root.GetKeyedServices. unkeyedAll and
// allKeyed are in registration order, so each collection lists its type's (or
// (type, key)'s) registrations in registration order, each element resolved by
// its own lifetime through serviceExpr (eval fix A4).
func emitGetKeyedServicesRootFull(buf *emitter, reg *plan.Registry, unkeyedAll, allKeyed []plan.Service) {

	buf.printf("func (r *Root) GetKeyedServices(t reflect.Type, key any) []any {\n")
	emitClosedGuard(buf, "r")

	if len(allKeyed) == 0 {
		buf.printf("\tif key != nil {\n")
		buf.printf("\t\treturn nil\n")
		buf.printf("\t}\n")
		if len(unkeyedAll) > 0 {
			seen := make(map[string]struct{})
			buf.openTypeSwitch()
			for _, s := range unkeyedAll {
				if _, dup := seen[s.GoType]; dup {
					continue
				}
				seen[s.GoType] = struct{}{}
				group := servicesByGoType(unkeyedAll, s.GoType)
				buf.typeCase(s.GoType)
				emitCollectionReturn(buf, group, "r")
			}
			buf.printf("\t}\n")
		}
		buf.printf("\treturn nil\n")
		buf.printf("}\n\n")
		return
	}

	buf.printf("\tif key == nil {\n")
	if len(unkeyedAll) > 0 {
		seen := make(map[string]struct{})
		buf.printf("\t\tswitch t {\n")
		for _, s := range unkeyedAll {
			if _, dup := seen[s.GoType]; dup {
				continue
			}
			seen[s.GoType] = struct{}{}
			group := servicesByGoType(unkeyedAll, s.GoType)
			buf.printf("\t\tcase reflect.TypeFor[%s]():\n", s.GoType)
			emitCollectionReturnIndented(buf, group, "r", "\t\t")
		}
		buf.printf("\t\t}\n")
	}
	buf.printf("\t\treturn nil\n")
	buf.printf("\t}\n")

	emitAnyKeyQueryBranch(buf, reg, "r")

	goTypes := distinctGoTypes(allKeyed)
	buf.openTypeSwitch()
	for _, goType := range goTypes {
		buf.typeCase(goType)
		buf.printf("\t\tswitch key {\n")
		group := keyedServicesByGoType(allKeyed, goType)
		keys := distinctKeys(group)
		for _, key := range keys {
			matches := keyedServicesByKey(group, key)
			buf.printf("\t\tcase %s:\n", key)
			emitKeyedCollectionReturn(buf, matches, "r")
		}
		buf.printf("\t\t}\n")
	}
	buf.printf("\t}\n")

	buf.printf("\treturn nil\n")
	buf.printf("}\n\n")
}

func emitCollectionReturnIndented(buf *emitter, group []plan.Service, recv, indent string) {
	hasErrTransient := false
	for _, s := range group {
		if s.Lifetime == plan.Transient && s.CtorErr {
			hasErrTransient = true
			break
		}
	}
	if hasErrTransient {
		for i, s := range group {
			if s.Lifetime == plan.Transient && s.CtorErr {
				buf.printf("%s\tv%d, err := %s\n", indent, i, serviceExpr(recv, s))
				buf.printf("%s\tif err != nil {\n", indent)
				buf.printf("%s\t\tpanic(err)\n", indent)
				buf.printf("%s\t}\n", indent)
			}
		}
		buf.printf("%s\treturn []any{", indent)
		for i, s := range group {
			if i > 0 {
				buf.printf(", ")
			}
			if s.Lifetime == plan.Transient && s.CtorErr {
				buf.printf("v%d", i)
			} else {
				buf.printf("%s", serviceExpr(recv, s))
			}
		}
		buf.printf("}\n")
	} else {
		buf.printf("%s\treturn []any{", indent)
		for i, s := range group {
			if i > 0 {
				buf.printf(", ")
			}
			buf.printf("%s", serviceExpr(recv, s))
		}
		buf.printf("}\n")
	}
}

// emitKeyedCollectionReturn writes the return of a keyed collection resolve; it
// shares emitCollectionReturnIndented so error-returning transients are bound
// and panic exactly as in the unkeyed collections.
func emitKeyedCollectionReturn(buf *emitter, services []plan.Service, recv string) {
	emitCollectionReturnIndented(buf, services, recv, "\t\t")
}

// emitAnyKeySingleGuard emits the AnyKey single-resolve guard shared by Root and
// scope GetKeyedService. AnyKey is a query-only sentinel: a single-value resolve
// ALWAYS panics, intercepted after the nil check and BEFORE the type switch, so it
// panics even with no keyed registration or a matching concrete key (AD-17). The
// panic value comes from godi.AnyKeySingleResolveError — the SAME error source the
// runtime uses — so generated code needs no fmt import (D-2).
func emitAnyKeySingleGuard(buf *emitter) {
	buf.printf("\tif key == godi.AnyKey {\n")
	buf.printf("\t\tpanic(godi.AnyKeySingleResolveError(t))\n")
	buf.printf("\t}\n")
}

// emitAnyKeyQueryBranch emits the GetKeyedServices(AnyKey) branch shared by Root
// and scope. It returns every concrete-keyed service of type t in REGISTRATION
// order — reg.KeyedServices() is registration-ordered, NOT lifetime/topo-ordered,
// so interleaved keys come back un-grouped (ResolveKeyedServicesAnyKeyOrdering,
// AC2). Unkeyed and nil-key services never enter the keyed registry, so they are
// excluded for free. recv is "r" (Root) or "s" (scope); the per-service field
// references reuse emitKeyedCollectionReturn, identical to the concrete-key path,
// so AnyKey-query and concrete-key resolution share the same instances.
func emitAnyKeyQueryBranch(buf *emitter, reg *plan.Registry, recv string) {
	keyed := reg.KeyedServices()
	buf.printf("\tif key == godi.AnyKey {\n")
	if len(keyed) > 0 {
		buf.printf("\t\tswitch t {\n")
		for _, goType := range distinctGoTypes(keyed) {
			group := keyedServicesByGoType(keyed, goType)
			buf.printf("\t\tcase reflect.TypeFor[%s]():\n", goType)
			emitKeyedCollectionReturn(buf, group, recv)
		}
		buf.printf("\t\t}\n")
	}
	buf.printf("\t\treturn nil\n")
	buf.printf("\t}\n")
}

func distinctGoTypes(services []plan.Service) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, s := range services {
		if _, ok := seen[s.GoType]; ok {
			continue
		}
		seen[s.GoType] = struct{}{}
		out = append(out, s.GoType)
	}
	return out
}

func distinctKeys(services []plan.Service) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, s := range services {
		if _, ok := seen[s.Key]; ok {
			continue
		}
		seen[s.Key] = struct{}{}
		out = append(out, s.Key)
	}
	return out
}

func keyedServicesByGoType(services []plan.Service, goType string) []plan.Service {
	var out []plan.Service
	for _, s := range services {
		if s.GoType == goType {
			out = append(out, s)
		}
	}
	return out
}

func keyedServicesByKey(services []plan.Service, key string) []plan.Service {
	var out []plan.Service
	for _, s := range services {
		if s.Key == key {
			out = append(out, s)
		}
	}
	return out
}
