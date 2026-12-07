# rtx（S4）

RTXSAPILib（RTX 服务端 SDK / APIObject.dll / :8006）的 sink 实测用例。
按 010 文档：S3（test-com-server 干净环境）通过后，才在此接 RTX 的 OnRecvMessage。

RTX 组件是 32 位，必须 `GOARCH=386`。事件源是 `rootObj.CreateAPIObj` 返回的 APIObj，
DISPID 用 ITypeInfo 现场发现（EventIID 由上层 rtxcom 提供），不硬编码。
