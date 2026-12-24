# 设计：导出作用域的具体类型

状态：已确认，已实现　日期：2026-12-24

## 目的

作用域已有类型化方法，但类型 `scope` 未导出，`CreateScope()` 又返回接口，其他包调用不到。导出后，直接持有
`*Root` 的代码（后台任务、启动代码、测试）可以在编译期发现漏掉的注册。通过 `godi.Provider` 接口创建作用域的
代码（如请求中间件）不受影响，也基本不受益。

## 行为

1. 生成的 `scope` 改名为 `RootScope`；用 `-root X` 时为 `XScope`。
2. `Root` 和 `RootScope` 各有 `NewScope() *RootScope`。关闭之后调用会 panic `ErrProviderClosed`。
3. `CreateScope() godi.Scope` 的签名和行为不变，返回的动态类型就是 `*RootScope`。
4. 会生成同名方法的服务在生成时被拒绝：名为 `NewScope` 的服务，以及名为 `Scope` 的 transient。

## 影响

所有容器需要重新生成。包内已有 `RootScope` 时改名或传 `-root`；同包代码里的 `*scope` 改为 `*RootScope`。

## 考虑过的方案

- **改名并导出（已选）。** 只有一个名字，文档里能看到方法。
- **保留 `scope`，加导出别名。** 不破坏同包代码，但文档里看不到方法，且同一类型有两个名字。
- **让 `CreateScope()` 返回具体类型。** 不可行：`godi.Provider` 要求返回 `godi.Scope`，Go 不支持协变返回类型。
