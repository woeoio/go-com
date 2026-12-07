# rtx（S4）

RTXSAPILib（RTX 服务端 SDK / APIObject.dll / :8006）的 sink 实测用例。
按 010 文档：S3（test-com-server 干净环境）通过后，才在此接 RTX 的 OnRecvMessage。

RTX 组件是 32 位，必须 `GOARCH=386`。事件源是 `rootObj.CreateAPIObj` 返回的 APIObj，
不是根对象本身。

## 当前进展（2026-12-07）

| 用例 | 状态 | 结果 |
|---|---|---|
| T1 根对象创建 | PASS | `RTXSAPIRootObj.RTXSAPIRootObj` 在 386 下创建成功 |
| T2 CreateAPIObj + 属性读写 | PASS | `CreateAPIObj` 返回 IDispatch；ServerIP/ServerPort/AppGUID/AppName 设置并回读一致（不调 `RegisterApp`，不依赖 RTX Server 在线） |
| T3 事件 IID 发现 | PASS | 用 `IConnectionPointContainer.EnumConnectionPoints` 得到 EventIID=`{419C3FFC-4342-4353-8321-C119DE237207}` |
| T4 Advise/Unadvise | PASS | 用发现的 EventIID 调 `sink.Subscribe` 成功建立/关闭连接点订阅，证明 IID 不是误读 |
| T3 事件 DISPID 名称表 | 待补 | RTX APIObj 没有 `IProvideClassInfo`；`ITypeInfo` 路径能拿接口类型信息但没找到 SOURCE 接口，DISPID 表暂为空，Handler 目前需显式传 |

## 本次发现

- RTXSAPIObj 不实现 `IProvideClassInfo`；go-ole 的 `(*IDispatch).GetTypeInfo` 少传了 `iTInfo` 参数，386 下会访问违例，已在 `sink` 内用正确的 vtable 调用替代。
- `IConnectionPoint::GetConnectionInterface` 在 .NET comhost 与 RTXSAPIObj 上实测都是把 **16 字节 GUID 直接写进调用方缓冲区**，不是 go-ole 声明里的 `IID**`；传 `**GUID` 会让 GUID Data1 覆盖指针变量并崩溃。
- 事件 IID 优先从连接点枚举获取，不依赖 TypeLib；这样 test-com-server（无 TypeLib）和 RTX（无 IProvideClassInfo）都能自动发现。

## 运行

```bash
GOARCH=386 go test -tags=integration -count=1 -v ./examples/rtx
```
