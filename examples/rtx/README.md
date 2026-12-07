# rtx（S4/S5）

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
| T3 事件 DISPID 名称表 | PASS | 用对象类型信息所属 `ITypeLib.GetTypeInfoOfGuid` 按事件 IID 反查：`OnRecvMessage` DispID=1，`OnAppStop` DispID=2 |
| T4 Advise/Unadvise | PASS | 用发现的 EventIID 调 `sink.Subscribe` 成功建立/关闭连接点订阅，证明 IID 不是误读 |
| T5 真实 Server 注册 | PASS | `GOCOM_RTX_SERVER=192.168.168.232` 下 `RegisterApp` 成功，`UnRegisterApp` 清理成功；事件泵在注册期间稳定，未收到消息符合预期 |

## 本次发现

- RTXSAPIObj 不实现 `IProvideClassInfo`；go-ole 的 `(*IDispatch).GetTypeInfo` 少传了 `iTInfo` 参数，386 下会访问违例，已在 `sink` 内用正确的 vtable 调用替代。
- `IConnectionPoint::GetConnectionInterface` 在 .NET comhost 与 RTXSAPIObj 上实测都是把 **16 字节 GUID 直接写进调用方缓冲区**，不是 go-ole 声明里的 `IID**`；传 `**GUID` 会让 GUID Data1 覆盖指针变量并崩溃。
- 事件 IID 优先从连接点枚举获取，不依赖 TypeLib；这样 test-com-server（无 TypeLib）和 RTX（无 IProvideClassInfo）都能自动发现。
- DISPID/名称表通过 `ITypeInfo.GetContainingTypeLib` → `ITypeLib.GetTypeInfoOfGuid(EventIID)` 补齐；拿不到时 `Discover` 仍返回 IID，调用方可显式传 DISPID。
- RTX Server 的 `RegisterApp` 要求 `AppName` 是服务端认可的名称；任意自定义名会报“无效的应用名”。SDK 文档示例名 `RTXSTestApp` 可用。`ServerPort` 文档类型是 `short`，Go 侧应传 `int16`。

## 运行

```bash
# 不依赖 RTX Server 在线：T1–T4
GOARCH=386 go test -tags=integration -count=1 -v ./examples/rtx

# 连接真实 RTX Server：追加 T5（默认跳过）
GOCOM_RTX_SERVER=192.168.168.232 GOARCH=386 \
  go test -tags=integration -count=1 -v -run TestT5 ./examples/rtx
```

T5 可用环境变量：

- `GOCOM_RTX_SERVER`：服务器地址，如 `PVE-RTX2015` 或 `192.168.168.232`
- `GOCOM_RTX_SERVER_PORT`：默认 `8006`
- `GOCOM_RTX_APP_GUID`：默认 SDK 示例 GUID
- `GOCOM_RTX_APP_NAME`：默认 `RTXSTestApp`
- `GOCOM_RTX_FILTER_REQUEST_TYPE`：默认 `Tencent.RTX.IM`
