# go-com

通用 Go COM 工具包：在 Windows 上用 Go 调用 COM 组件、订阅 COM 事件，以及（三期）把 Go 编译成 COM 服务器 DLL。

零侵入 `github.com/go-ole/go-ole`：不 fork、不改源码、不 vendor，只依赖其公开 API，IDispatch sink 的 vtable 自行实现。

## 子包

| 包 | 状态 | 职责 |
|---|---|---|
| `vtable` | 一期 | 通用 COM vtable 底座：IUnknown 三方法、IDispatch 七方法、stdcall 函数指针绑定 |
| `sink` | 一期 | dispinterface 事件订阅：DISPID 路由、STA 消息泵、VARIANT 转换、DISPPARAMS 逆序 |
| `internal/compat` | 一期 | go-ole 版本适配层（v2.0 迁移只改这里） |
| `internal/comerr` | 一期 | HRESULT 常量与错误包装 |
| `server` | 三期 | Go 编译 COM 服务器 DLL（对标 VB6 ActiveX DLL） |

## 设计文档

详见 `D:/code/rtx/viim/ai/007~011`：
- 009：go-ole sink 可行性与通用 sink 定位
- 010：sink 完整实现方案（API、阶段、go/no-go）
- 011：本仓库归属与骨架设计

## 事件发现

`sink.Discover` / `DiscoverDispatch` 采用两层策略：

1. 从 `IConnectionPointContainer.EnumConnectionPoints` 直接取事件 IID；
2. 再由对象类型信息所属 `ITypeLib.GetTypeInfoOfGuid(EventIID)` 反查事件接口，补齐 DISPID/名称表。若组件没有 TypeLib，仍返回已实证的 IID，调用方可显式传 DISPID。

## STA 消息泵：什么时候必须

**这不是 RTX 独有，而是 COM 连接点事件的通用规则**：只要 sink 位于 STA，且事件由另一个 apartment / 线程跨线程投递过来，COM 就把回调打包成一条窗口消息投进该 STA 的隐藏消息队列。这个队列**必须由 STA 线程自己泵**（`PeekMessage` + `DispatchMessage`）才会出队，否则 `Advise` 会成功、回调却永远不触发——表现就是"注册成功但收不到事件"。

判定表：

| 场景 | 是否需要 `sink.PumpSTA()` |
|---|---|
| sink 与事件源在**同一 STA 线程**（同线程直接触发） | 否 —— 直接虚表调用，不过 marshal |
| 跨线程 / 跨 apartment → sink 在 **STA** | **是** —— 消息不泵就滞留在队列 |
| sink 在 **MTA**（`COINIT_MULTITHREADED`） | 否 —— RPC 工作线程直接回调，但 handler 必须线程安全 |
| **vtable 事件**（如 RTXC 客户端 SDK） | 通常否 —— 直接函数指针，但仍受线程亲和性约束 |

为什么在 VB6 / C# 里"从来没这回事"：VB6 窗体、WinForms / WPF 的 `Application.Run()` 本身就带消息循环，框架替你泵了。go-ole 只做了 `CoInitializeEx`，它建立 STA 但**不提供消息循环**，所以这一环要调用方自己补。

用法要点：

- 在创建 / 订阅 COM 对象的**同一线程**上调用 `sink.PumpSTA()`，不能挪到别的 goroutine。
- 该线程必须 `runtime.LockOSThread()` 固定 OS 线程，否则 goroutine 迁移会让 STA 与队列错位。
- 在事件等待循环里配合 ticker 反复调用（如 10ms），或嵌入自己的消息循环。
- 事件参数里的 `IDispatch` / `IUnknown` 只在回调期间有效；`sink` 会先 `AddRef`，消费方用完必须 `Release`。

本项目实测对照：`examples/testcomserver` 的 `FireEvent()` 由测试在同一线程调用，属表中第一行，不加泵也能收到；`examples/rtx` 的 `OnRecvMessage` 由 RTX Server 从另一个线程推过来，属第二行，加了 `sink.PumpSTA()` 才通。

## 约定

- Windows only；x86（386）与 amd64 双目标，RTX 场景用 386。
- Go 1.21+；go-ole 锁定 v1.3.0。
- sink 包**不含任何业务概念**（无 RTX/OnRecvMessage 等），业务 DISPID 表放上层。
- 脚本一律 Python；不写 PowerShell 业务逻辑。

## 许可证

MIT
