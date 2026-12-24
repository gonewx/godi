# 设计：NewRoot 接收运行时值

状态：已确认，已实现　日期：2026-12-24

## 目的

让宿主先准备好配置、外部连接这类运行时才有的值，再创建容器。单例在 `NewRoot()` 里就构造完，而现在值只能
通过包级变量或"先建容器、再填值"的可变对象传入。wicket 因此用了可变的 `ServerConfig` 和 11 个 lazy 包装。

## 用法

```go
func register() {
    var r godi.Registry
    godi.AddInput[*ServerConfig](&r)
    godi.AddSingleton[Store, PgStore](&r) // NewPgStore(cfg *ServerConfig)
}

root, err := di.NewRoot(cfg) // func NewRoot(serverConfig *ServerConfig) (*Root, error)
```

## 行为

1. **签名**：每个输入是 `NewRoot` 的一个参数，按注册的源码位置排列。没有输入时签名不变。
2. **解析**：输入等同于已经构造好的无 key 单例。构造函数参数、工厂、`Get`、`GetServices`、类型化访问器和作用域
   都能取到它。同一类型另有 `AddSingleton` 等注册时，仍按"后注册者胜出"处理。
3. **所有权**：值归调用方，关闭容器和构建失败时都不关闭它。例外沿用现有规则：形态 B 工厂若把输入
   原样返回，它就成了工厂的产物，容器会关闭它。文档会写明这一点。
4. **nil**：指针、接口、函数、channel 类型的输入为 nil 时，`NewRoot` 在构造任何单例之前返回 error，指出是哪个输入。
   nil 的 slice 和 map 是合法的空集合，不报错。接口里装着 nil 指针时检测不到。
5. **重新生成**：旧容器的 `NewRoot` 参数与新调用不符时，不阻止生成。应先更新包内的调用处，再重新生成。
6. **生成时拒绝**：同一类型声明两次输入（类型别名算同一类型）；标记写在控制流里，或写在读不到的地方（沿用现有检查）。

## 改动范围

| 位置 | 改动 |
|---|---|
| `dsl.go` | 新增标记 `AddInput[T any](r *Registry) *Registry` |
| `plan` | `Service` 增加输入标志；输入没有依赖，生命周期为 singleton |
| `cmd/godi-gen` | 识别标记，拒绝重复输入 |
| `internal/genlib` | 生成参数、nil 检查和字段赋值；参数名避开 Go 关键字、导入名和生成代码自己的名字 |
| `runtime` | 新增 `AddInput[T](b, value)`，让两个 provider 仍可对照测试 |
| 文档 | README、`docs/{en,zh}`、skill、两份 CHANGELOG |

先写失败的测试。一致性用例放在单独的包里，不改变现有 `conformance/codegen` 容器的 `NewRoot()` 签名。
用 wicket 和 gois 的副本确认：没有输入的容器，生成结果除版本行外不变。

## 不做

- 带 key 的输入、每个作用域各自的输入（如当前请求）。
- 修改 wicket。
- 第 8 组另外两项：给注册起固定名字、开放作用域的类型化访问器。

## 考虑过的方案

- **A：值作为 `NewRoot` 的参数（已选）。** 漏传是编译错误。代价是每增加一个输入，所有调用处都要改。
- **B：值放进 `Inputs` 结构体。** 增加输入不破坏调用处，但漏填能通过编译。
- **C：把注册函数的参数当作输入。** 不需要新标记，但多个注册函数的参数如何合并、排序不直观。

## 实现时自行决定

参数的具体命名、错误文案、生成代码的内部结构。
