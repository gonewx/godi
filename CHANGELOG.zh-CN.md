[English](./CHANGELOG.md) | 中文

# 变更日志

godi 所有值得注意的变更都记录在这里。格式遵循
[Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号规则见 README
的[版本策略](./README.zh-CN.md#版本策略)一节。

生成器（`cmd/godi-gen`）与库同属一个模块，共用一个版本号。

## [Unreleased]

## [0.3.0] - 2026-12-24

### 升级

1. 重新生成所有容器。
2. 把标记移出 `if` / `for` / `switch` / `select`；把由其他包的函数完成的注册移进被分析的包。
   生成器会逐条给出位置。
3. 名称和类型都相同的重复注册，把 `root.X()`、`root.X__2()`、`root.NewX()` 换成 `GetRequired`、
   `GetServices` 或键控注册。
4. 如果包里有名为 `RootScope` 或 `rootTypeIndex` 的声明，改名或传 `-root`。
5. 在容器所在的包里，把类型 `scope` 换成 `RootScope`。

### Added

- 容器和作用域新增 `NewScope()`，返回作用域的具体类型，其他包因此可以使用作用域的类型化访问器。
  `CreateScope()` 仍返回 `godi.Scope`。
- `godi.AddInput[T]` 声明一个由调用方传给容器的值：它成为 `NewRoot` 的参数，解析方式与 singleton 相同。
  容器从不关闭它。指针、接口、函数或 channel 为 nil 时报告 `godi.ErrNilInput`。没有输入的容器，
  `NewRoot()` 不变。运行时 provider 有对应的 `runtime.AddInput`。
- 生成器新增 `-root <Name>`，用来命名容器类型，适用于已经声明了 `Root`、`NewRoot` 或 `RootScope` 的包。
  这类冲突会连同位置一起报告。
- 容器生成到同一个包时，形态 A 接受未导出的构造函数 `newFoo`，对应 `Foo` 和 `foo`。`New{Impl}` 仍然
  优先。
- 形态 A 的构造函数和 `activator` 的构造函数可以是可变参数的。容器会传入元素类型的全部注册，没有就
  不传；activator 传入其他参数用剩的显式实参。
- `runtime.Disposer.Discard` 释放构建失败后留下的实例，由生成的容器调用。

### Changed

- **破坏性变更：** 生成的作用域类型改为导出，名字从 `scope` 变为 `RootScope`。会生成 `NewScope` 方法的
  服务（名为 `NewScope` 的服务，或名为 `Scope` 的 transient）会被拒绝。
- **破坏性变更：** `if`、`for`、`switch`、`select` 里的标记会被拒绝。以前不管条件如何都会注册，
  `if` 的两个分支会同时生效。
- **破坏性变更：** 生成器读不到的注册会被拒绝，不再从容器里悄悄漏掉：接收 `godi.Registry` 的
  其他包函数和接口方法、泛型方法，以及当作函数值使用的标记或泛型辅助函数。
- **破坏性变更：** 名称和类型都相同的重复注册，不再导出 `X()`、`X__2()`、`NewX()`。以前新增一个文件
  就可能让这类访问器返回另一个实例，而且编译不报错。
- **破坏性变更：** singleton 的类型化访问器和 transient 的 `New<Name>()` 在 `Close` 之后会 panic
  `ErrProviderClosed`，与其他解析调用一致。以前会返回已释放的实例，或新建一个永远不释放的实例。
- 构造函数参数 `[]T` 在 `T` 没有任何注册时，如果 `T` 是具名接口就是空列表。以前算缺失依赖；其他元素
  类型仍然如此。
- `Close` 或 `CloseAsync` 方法里的 panic 不再从关闭容器的调用中抛出：它会作为 error 返回，其余实例照常
  释放。
- 服务类型达到 16 个的容器改用 map 查找服务。在有 159 个类型的容器里，最慢的一次查找约 16 ns。
- 生成器从导出数据读取依赖，读不了时退回源码。在大项目上，依赖编译过之后，CPU 时间降到三分之一，内存
  不到一半。`golang.org/x/tools` 升级到 v0.52.0。
- 缺失的注册只报告一次，并列出依赖它的服务，不再每个服务各报一行。
- 实现不符合服务类型时，在注册的位置报告，并指出缺少的方法，不再指向并未写出的容器文件。
- 错误信息和生成的注释不再引用内部决策编号。
- `NewRoot()` 返回的 error 会指出是哪个 singleton 构造失败（新增辅助函数 `godi.ServiceBuildError`，
  由生成的容器调用）。
- `Get`、`GetRequired`、`GetServices` 与 `Provider.GetService` 的 godoc 写明：
  `Close` 之后解析会 panic `ErrProviderClosed`，不会按未命中处理。行为不变。
- `Get` 与各 `Add*Factory` 标记的 godoc 写明：工厂必须返回非 nil 实例。nil 接口值会被
  当作未注册，typed-nil 会被当作命中。行为不变。

### Fixed

- 类型别名和它指代的类型是同一个服务类型。以前会被拆成两个，导致 `GetRequired` 和 `GetServices`
  漏掉注册；用别名作 `Impl` 则会被拒绝。
- 形态 B 工厂捕获局部变量，或使用包级的 `r`、`s` 时会被拒绝，即使包里有同名标识符。以前会绑定到
  那个同名标识符，或绑定到容器本身。
- 封闭泛型实现配非泛型构造函数（`Repo[User]` 配 `NewRepo()`）不再让生成器崩溃；类型参数个数不一致
  会作为错误报告。
- `Foo` 同时注册为 `*Foo` 和 `IFoo` 时，需要 `*Foo` 的构造函数总是得到 `*Foo` 那条注册，与顺序无关。
  以前会生成失败。
- 开头相同的长字符串 key，以及只有非 ASCII 文字不同的 key（如 `"主库"` 和 `"从库"`）不再冲突。
- 依赖包编译不过时会如实报告，不再报 `invalid type is not registered`；目录里的旧容器不再掩盖无法解析
  的 import。
- `go doc` 不再把生成代码标记显示为包文档。
- `NewRoot()` 或 `Builder.Build` 失败时，只实现 `CloseAsync` 的 singleton 也会释放。
- 运行时 provider：`Build` 的 error 会包装原因；singleton 按固定顺序构造，因此也按固定顺序释放；scoped
  服务之间的循环会 panic `ErrCircularDependency`，不再栈溢出；不可比较的 key 在解析时算未命中，在注册
  时给出明确的 panic。
- activator：与 nil 接口一起返回的 error 不再被类型错误取代；能接收全部显式实参的构造函数优先于会忽略
  其中一部分的更长的构造函数。

## [0.2.0] - 2026-11-13

这个版本改变了生成容器的形态和若干运行期行为。已有的容器都必须重新生成，见下面的“升级”。

### 升级

1. 升级库，然后把生成器作为 tool 记入 `go.mod`，让两者保持同一版本：
   `go get -tool github.com/gonewx/godi/cmd/godi-gen`。
2. 把每条指令改成
   `//go:generate go tool godi-gen -pkg <name> -out container_gen.go .`，
   再运行 `go generate ./...`。
3. 对 `NewRoot()` 返回的 error，把 `==` 比较换成 `errors.Is` / `errors.As`。
4. 检查返回容器外部实例（包级变量里的连接、`os.Stdout`）的形态 B 工厂。容器现在会关闭它；
   要保持它打开，就用一个没有 `Close` / `CloseAsync` 方法的类型包一层。
5. 检查以多种生命周期注册的服务类型：现在是最后注册的那个生效。

### Changed

- **破坏性变更：** `NewRoot()` 把构造失败作为 error 返回，不再 panic，并把原因包在
  `godi.BuildError` 里。这包括 singleton 构造函数或工厂里的 panic、构造过程中遇到的循环依赖，
  以及形态 B 工厂请求未注册的服务。
- **破坏性变更：** scoped 服务改为首次解析时构造。`NewRoot()` 和 `CreateScope()` 不再构造任何
  scoped 服务，所以 scoped 构造函数返回 error 不再让它们失败；这个 error 会在该服务首次被解析时
  以 panic 抛出。scoped 可释放对象按创建的逆序释放。
- **破坏性变更：** 形态 B 工厂返回的值，只要动态类型实现了 `io.Closer` 或
  `godi.AsyncDisposable`，就会被追踪并释放，包括容器外部持有的实例。含形态 B 服务的容器多出一个
  `CloseAsync` 方法。
- **破坏性变更：** 同一服务类型以多种生命周期注册时，`GetService` 返回最后注册的那个，
  `GetServices` 按注册顺序返回全部，两个 provider 一致。此前由固定的
  singleton → scoped → transient 优先级决定结果。
- **破坏性变更：** 生成器读不出的 godi 标记调用（例如位于不受支持的泛型 helper 里）现在是错误。
  此前只给警告，该注册被静默丢弃。
- **破坏性变更：** 从 `plan.Registry` 删除了 `SingletonsTopo`、`ScopedTopo`、
  `KeyedSingletonsTopo` 和 `KeyedScopedTopo`。生成的容器不再依赖静态接线顺序。
- 文档推荐的生成器运行方式改为 `go.mod` 的 `tool` 指令（`go get -tool …`，然后
  `go tool godi-gen`），不再是 `go install …@latest`。

### Added

- 生成器在写出容器之前先对它做类型检查，检查不通过时不写出任何内容。此前会产出不可编译文件的七种
  写法，现在要么能正确生成，要么在生成期被拒绝。
- 可以识别省略了类型实参的标记调用，例如
  `godi.AddSingletonFactory(&r, func(p godi.Provider) Logger { … })`。
- `godi.BuildError`、`godi.CircularDependencyError` 和 `godi.ErrCircularDependency`，
  用于描述 `NewRoot()` 的失败。
- `godi.CloseGuard`：可重入、只执行一次的关闭辅助类型，供生成的容器使用。
- `runtime.Disposer.TrackAny`：按动态类型追踪一个值以便释放。
- 两种语言的 README 都增加了“已知限制”一节。
- `godi-gen -version` 打印生成器版本。每个生成的容器都在第二行记录这个版本
  （`// godi-gen version: v0.2.0`），所以容器若不是由 `go.mod` 里那个库版本对应的生成器生成，
  会表现为产物漂移。

### Fixed

- 生成的容器不再向依赖 `[]T` 的 scoped 服务、或经由 transient 依赖另一个 scoped 服务的 scoped
  服务注入 nil。
- 以具名函数形式给出的形态 B 工厂，不再拿到尚未构造的依赖。
- 不带 key 注册的形态 B 工厂可以解析 keyed singleton。
- 多个 goroutine 同时解析可释放的 transient 不再丢失释放追踪。`Disposer` 现在可以并发使用。
- 在可释放对象的 `Close()` 里调用容器的 `Close()`，runtime provider 不再死锁。
- 构造函数签名变更、已注册类型被重命名或删除之后，重新生成不再被上一次的 `container_gen.go`
  卡住。
- keyed 形态 A 构造函数返回 `(T, error)`、两个服务共用一个构造函数返回 error 的 transient、
  容器里唯一的可释放服务是形态 A transient，这三种情况现在生成的代码可以编译。

## [0.1.1] - 2026-08-22

工具链与依赖收尾，没有 API 变更。

### Changed

- 通过 `mise.toml` 把工具链钉在 Go 1.27.0（2026-08-19 GA）。
- `golang.org/x/tools` 从 v0.47.0 升级到 v0.49.0；生成器产物逐字节不变。
- 重写了两种语言的 README 与 Quick Start，并把各份指南同步到 GA 工具链。

## [0.1.0] - 2026-07-31

首个公开发布版本。

### Added

- 编译期依赖注入：用静态标记调用声明依赖图，`godi-gen` 经 `go/packages` 静态分析产出装配代码，
  主路径零反射。
- 三种生命周期（singleton、scoped、transient）、键控服务、开放泛型的显式封闭注册、
  作用域内 LIFO 释放、图非法则不产码。
- 要求 Go 1.27 或更高版本。

[Unreleased]: https://github.com/gonewx/godi/compare/v0.3.0...HEAD
[0.3.0]: https://github.com/gonewx/godi/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/gonewx/godi/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/gonewx/godi/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/gonewx/godi/releases/tag/v0.1.0

---

[English version →](./CHANGELOG.md)
