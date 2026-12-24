English | [中文](./CHANGELOG.zh-CN.md)

# Changelog

All notable changes to godi are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
the policy in the README's [Versioning](./README.md#versioning) section.

The generator (`cmd/godi-gen`) and the library are one module and share one
version number.

## [Unreleased]

### Upgrading

1. Regenerate every container.
2. Move markers out of `if` / `for` / `switch` / `select`, and registrations made by functions
   of other packages into the analyzed package. The generator reports each one with its position.
3. Where registrations share a name and a type, replace `root.X()`, `root.X__2()` and
   `root.NewX()` with `GetRequired`, `GetServices` or keyed registrations.

### Changed

- **Breaking:** a marker inside `if`, `for`, `switch` or `select` is rejected. It used to be
  registered regardless of the condition, so both branches of an `if` took effect.
- **Breaking:** registrations the generator cannot read are rejected instead of being left out of
  the container: functions of other packages and interface methods taking a `godi.Registry`,
  generic methods, and markers or generic helpers used as function values.
- **Breaking:** registrations that share both name and type no longer get an exported `X()`,
  `X__2()` or `NewX()`. Adding a file could make such an accessor return another instance
  without a compile error.
- **Breaking:** typed accessors of singletons and `New<Name>()` of transients panic with
  `ErrProviderClosed` after `Close`, like every other resolution call. They used to return a
  released instance, or build one that was never released.
- The error from `NewRoot()` names the singleton whose construction failed (new helper
  `godi.ServiceBuildError`, called by generated containers).
- Godoc for `Get`, `GetRequired`, `GetServices` and `Provider.GetService` now
  states that resolving after `Close` panics with `ErrProviderClosed` instead of
  reporting a miss. Behavior is unchanged.
- Godoc for `Get` and the `Add*Factory` markers now states that factories must
  return a non-nil instance: a nil interface value resolves as unregistered, and
  a typed nil resolves as a hit. Behavior is unchanged.

### Fixed

- A type alias and the type it denotes are one service type. They used to be split in two, so
  `GetRequired` and `GetServices` missed registrations; an alias as `Impl` was rejected.
- A form B factory that captures a local variable, or uses a package-level `r` or `s`, is rejected
  even when the package has a namesake. It used to bind to that namesake or to the container.
- A closed generic implementation with a non-generic constructor (`Repo[User]` with `NewRepo()`)
  no longer crashes the generator; mismatched type parameters are reported as an error.

## [0.2.0] - 2026-11-13

This release changes the shape of generated containers and several run-time
behaviors. Every existing container must be regenerated; see "Upgrading" below.

### Upgrading

1. Upgrade the library, then record the generator as a tool so both stay at the
   same version: `go get -tool github.com/gonewx/godi/cmd/godi-gen`.
2. Change each directive to
   `//go:generate go tool godi-gen -pkg <name> -out container_gen.go .`
   and run `go generate ./...`.
3. Replace `==` comparisons on the error returned by `NewRoot()` with
   `errors.Is` / `errors.As`.
4. Review form B factories that return an instance owned outside the container
   (a package-level connection, `os.Stdout`). The container now closes it; wrap
   it in a type without `Close` / `CloseAsync` to keep it open.
5. Review service types registered with more than one lifetime: the last
   registration now wins.

### Changed

- **Breaking:** `NewRoot()` returns construction failures as an error instead
  of panicking, and wraps the cause in `godi.BuildError`. This covers a panic in
  a singleton constructor or factory, a dependency cycle reached during
  construction, and a form B factory that asks for an unregistered service.
- **Breaking:** scoped services are built on first resolution. `NewRoot()` and
  `CreateScope()` no longer construct any scoped service, so a scoped
  constructor that returns an error no longer fails them; the error is raised as
  a panic when that service is first resolved. Scoped disposables are released
  in reverse order of creation.
- **Breaking:** whatever a form B factory returns is tracked for disposal when
  its dynamic type implements `io.Closer` or `godi.AsyncDisposable`, including
  instances held outside the container. Containers with form B services gain a
  `CloseAsync` method.
- **Breaking:** when one service type is registered with several lifetimes,
  `GetService` returns the last registration and `GetServices` returns all of
  them in registration order, in both providers. Previously a fixed
  singleton → scoped → transient priority decided the result.
- **Breaking:** a godi marker call the generator cannot read (for example inside
  an unsupported generic helper) is an error. Previously it was a warning and
  the registration was silently dropped.
- **Breaking:** removed `SingletonsTopo`, `ScopedTopo`, `KeyedSingletonsTopo`
  and `KeyedScopedTopo` from `plan.Registry`. Generated containers no longer
  depend on a static wiring order.
- The documented way to run the generator is the `go.mod` `tool` directive
  (`go get -tool …`, then `go tool godi-gen`) instead of `go install …@latest`.

### Added

- The generator type-checks the container it is about to emit and writes
  nothing when the check fails. Seven shapes that used to produce a file that
  did not compile are now either emitted correctly or rejected at generation
  time.
- Marker calls with inferred type arguments, such as
  `godi.AddSingletonFactory(&r, func(p godi.Provider) Logger { … })`, are
  recognized.
- `godi.BuildError`, `godi.CircularDependencyError` and
  `godi.ErrCircularDependency` describe `NewRoot()` failures.
- `godi.CloseGuard`, a re-entrant once-only close helper used by generated
  containers.
- `runtime.Disposer.TrackAny`, which tracks a value for disposal by its dynamic
  type.
- README "Known Limitations" sections in both languages.
- `godi-gen -version` prints the generator version. Every generated container
  records it on its second line (`// godi-gen version: v0.2.0`), so a container
  generated by a different version than the library in `go.mod` shows up as
  drift.

### Fixed

- Generated containers no longer inject nil into a scoped service that depends
  on `[]T`, or on another scoped service through a transient.
- A form B factory given as a named function no longer receives dependencies
  that have not been built yet.
- A form B factory registered without a key can resolve a keyed singleton.
- Resolving disposable transients from several goroutines no longer loses
  disposal tracking. `Disposer` is now safe for concurrent use.
- Calling the container's `Close()` from inside a disposable's `Close()` no
  longer deadlocks the runtime provider.
- Regeneration no longer fails on the previous `container_gen.go` after a
  constructor signature changes or a registered type is renamed or removed.
- Keyed form A constructors returning `(T, error)`, two services sharing a
  transient whose constructor returns an error, and a container whose only
  disposable is a form A transient now generate code that compiles.

## [0.1.1] - 2026-08-22

Toolchain and dependency closeout; no API changes.

### Changed

- Pinned the toolchain to Go 1.27.0 (GA 2026-08-19) through `mise.toml`.
- Upgraded `golang.org/x/tools` from v0.47.0 to v0.49.0; generator output is
  byte-identical.
- Reworked the README and the Quick Start in both languages and synced the
  guides to the GA toolchain.

## [0.1.0] - 2026-07-31

First public release.

### Added

- Compile-time dependency injection: static marker calls declare the graph, and
  `godi-gen` emits the wiring code through `go/packages` static analysis, with
  no reflection on the main path.
- Three lifetimes (singleton, scoped, transient), keyed services, explicitly
  closed registration of open generics, LIFO disposal per scope, and no output
  for an illegal graph.
- Requires Go 1.27 or later.

[Unreleased]: https://github.com/gonewx/godi/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/gonewx/godi/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/gonewx/godi/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/gonewx/godi/releases/tag/v0.1.0

---

[中文版 →](./CHANGELOG.zh-CN.md)
