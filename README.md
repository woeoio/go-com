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

## 事件发现与 STA

`sink.Discover` / `DiscoverDispatch` 采用两层策略：

1. 从 `IConnectionPointContainer.EnumConnectionPoints` 直接取事件 IID；
2. 再由对象类型信息所属 `ITypeLib.GetTypeInfoOfGuid(EventIID)` 反查事件接口，补齐 DISPID/名称表。若组件没有 TypeLib，仍返回已实证的 IID，调用方可显式传 DISPID。

部分组件（如 RTXSAPIObj）把事件投递到创建对象的 STA 消息队列。调用方需在创建/订阅 COM 对象的线程上周期性调用 `sink.PumpSTA()`，否则 COM 回调不会到达。事件参数里的 `IDispatch`/`IUnknown` 由 `sink` AddRef，消费方用完需 Release。

## 约定

- Windows only；x86（386）与 amd64 双目标，RTX 场景用 386。
- Go 1.21+；go-ole 锁定 v1.3.0。
- sink 包**不含任何业务概念**（无 RTX/OnRecvMessage 等），业务 DISPID 表放上层。
- 脚本一律 Python；不写 PowerShell 业务逻辑。

## 许可证

MIT
