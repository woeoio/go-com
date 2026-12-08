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
| T6 OnRecvMessage 端到端 | PASS | rtx-proto 模拟 `Dong` 登录并发 IM 给 `dzh`；sink 收到 `OnRecvMessage`，解析出 `Sender=Dong`、`Receivers=dzh`、`Content` 为完整 RTXCData |
| T7 反复订阅/退订 100 次 | PASS | `rtx_t7_stress_test.go`：同一 `RTXSAPIObj` 循环 Subscribe/Close 100 次，同时订阅 OnRecvMessage+OnAppStop。goroutine 2→2 (peak 2)、heap 0.27→0.32MB，无泄漏无崩溃。不依赖 Server 在线 |
| T9 完整生命周期压力测试 | PASS | `rtx_lifecycle_stress_test.go`：同一新 GUID 循环 Register→Start→Subscribe→Close→Stop→UnRegister。前 64 轮 goroutine 2→2、heap 0.27→0.30MB 无泄漏；第 65 轮 `StartApp` 报 -17714。测试识别为已知边界并优雅停止。注：初判为"RegisterApp 占槽"，T10 对照实验推翻——真正根因见 T10 |
| T10 StartApp 上限对照（正面对照） | PASS | `rtx_lifecycle_correct_test.go`：Register 一次 + 循环 Start/Stop 100 轮，**同样第 65 轮撞 -17714**。三个实验（纯 SDK 无 sink / 新建 APIObj / 全新 GUID）定位真因：**SDK DLL 进程内 `StartApp` 累计上限约 64，进程内跨 APIObj/GUID 共享、StopApp/UnRegisterApp 不释放，但进程退出即归零**。与 Register 编排、sink、GUID 均无关。生产硬约束：长驻进程 StartApp 累计不可超 ~64（含 OnAppStop 重连），到限重启进程即可恢复 |
| 多 DispID 路由（010 原 T6） | PASS | `sink/routing_windows_test.go`（白盒单测，CI 可跑）：DispID=1/2 各进各的 Handler、无串线，未订阅 DispID 被忽略；386/amd64 双架构全绿 |
| 72h 老化进程 | RUNNING | `examples/rtx/cmd/aging`：一个 rtx-proto 长连接每 3 秒发一次 IM、OnAppStop 事件驱动重连、1 分钟输出一次 goroutine/内存指标。已从定时反注册重订阅改为事件驱动 StartApp-only 重连（见下） |

## 本次发现

- RTXSAPIObj 不实现 `IProvideClassInfo`；go-ole 的 `(*IDispatch).GetTypeInfo` 少传了 `iTInfo` 参数，386 下会访问违例，已在 `sink` 内用正确的 vtable 调用替代。
- `IConnectionPoint::GetConnectionInterface` 在 .NET comhost 与 RTXSAPIObj 上实测都是把 **16 字节 GUID 直接写进调用方缓冲区**，不是 go-ole 声明里的 `IID**`；传 `**GUID` 会让 GUID Data1 覆盖指针变量并崩溃。
- 事件 IID 优先从连接点枚举获取，不依赖 TypeLib；这样 test-com-server（无 TypeLib）和 RTX（无 IProvideClassInfo）都能自动发现。
- DISPID/名称表通过 `ITypeInfo.GetContainingTypeLib` → `ITypeLib.GetTypeInfoOfGuid(EventIID)` 补齐；拿不到时 `Discover` 仍返回 IID，调用方可显式传 DISPID。
- RTX Server 的 `RegisterApp` 要求 `AppName` 是服务端认可的名称；任意自定义名会报“无效的应用名”。SDK 文档示例名 `RTXSTestApp` 可用。`ServerPort` 文档类型是 `short`，Go 侧应传 `int16`。
- RTXSAPIObj 的事件经 STA 消息队列投递（**这是 COM 连接点事件的通用机制，非 RTX 独有**；完整判定表见仓库根目录 `README.md` 的「STA 消息泵：什么时候必须」）。仅在 Go goroutine 上 `runtime.LockOSThread` + `CoInitializeEx` 不够，必须在同一线程周期性调用 `sink.PumpSTA()`，否则 `OnRecvMessage` 不会到达。C# WinForms / VB6 示例能收到，是因为它们自带 Windows 消息循环。
- `IRTXSAPIMessage` 这类接口参数只在 COM 回调期间有效。`sink.convertArgs` 现在会对 `IDispatch`/`IUnknown` 参数先 `AddRef`，消费方用完必须 `Release`。
- **重订阅所有权 bug（已修复）**：`sink.Subscribe` 曾用 `Close` 释放调用方借出的 `cfg.Dispatch`，第二次订阅时 RTXSAPIObj 已失效，`QueryInterface(IConnectionPointContainer)` 报 E_NOINTERFACE。现用 `ownsDisp` 区分所有权（借出不释放 / ProgID 自建才释放），并缓存首次发现的 EventIID。回归用例 `TestResubProbe` 覆盖这两种场景。
- **定时反注册重订阅是反面模式（已废弃）**：aging 原每 30 分钟 `StopApp→UnRegisterApp→Subscribe→RegisterApp→StartApp`，第 3 轮（90 分钟）报 `StartApp: 应用已启动` FATAL。根因是注册持久化 + Stop/UnRegister 错误被吞。已改为 **OnAppStop 事件驱动重连**：订阅 OnAppStop(DispID=2) → 退避（默认 5s，翻倍上限 60s）→ 只 `StartApp`，绝不反注册、不重订阅、不重新发现 IID。首启也改为「先 StartApp，仅 -12758 才 RegisterApp 一次」。正确性依据见 `D:/code/rtx/RTX-SDK-注册与重连避坑.md`。自测钩子 `-reconnect-test <间隔>` 可周期注入重连验证链路。
- **SDK 错误码提取坑**：`IDispatch::Invoke` 抛异常时 go-ole 返回 `OleError{hr=DISP_E_EXCEPTION(0x80020009), subError=ole.EXCEPINFO(值类型)}`，真正的 SDK 码（`EXCEPINFO.SCODE()=-12758`）藏在 SubError 里。只判断 `OleError.Code()` 会误判，必须取 `oe.SubError().(ole.EXCEPINFO).SCODE()`。
- **SDK StartApp 累计上限（T9 + T10 + 清空验证实测，已修正归因）**：`StartApp` 报 `-17714`「应用SDK:可以支持的应用已满」的真正根因是 **SDK DLL 进程内的全局计数器——本进程累计 `StartApp` 调用次数上限约 64**，进程内跨 APIObj、跨 GUID 共享，`StopApp`/`UnRegisterApp` 都不释放。**关键：进程退出即归零**——新进程用同一个 GUID、立刻就能从 0 重新开始，不是服务端僵尸注册、不是 TTL 过期。T9 初判"反复 RegisterApp 占槽"是错的，对照实验推翻：
  - 实验1：纯 SDK（Register 一次 + Start/Stop，无 sink）→ 同样第 65 轮满，排除 go-com/sink 责任；
  - 实验2：同进程新建 APIObj（同 GUID）→ 第 1 轮就满（上一个对象已耗 64 次），排除"每对象槽位"；
  - 实验3：全新 GUID（新进程）→ 仍第 65 轮满，排除 GUID 相关；
  - 加 100ms 间隔仍第 65 轮失败，排除时序。前 64 轮无泄漏，是配额限制非内存泄漏。
  - **清空验证**：实验A——用 T9 撞满的旧 GUID 起新进程 → 从第 1 轮重新开始、第 65 轮才满；实验B——撞满后 0 秒延迟起新进程同 GUID 跑 5 轮 → 全过。证明进程退出即清空、与等待时间无关。
  - **生产硬约束**：长驻进程的 `StartApp` 累计次数不可超过约 64 次，**包括 OnAppStop 重连触发的 StartApp**。设"重连次数上限（如 32）+ 到限主动退出由守护/systemd 拉起"，重启后计数器归零、同一 GUID 立即可用。这是比"注册持久化"更深一层的坑，正式项目必须设计到限重启机制。
- FATAL 路径的孤儿进程：`os.Exit` 跳过 defer，现改为显式 `fail()` 先 cancel rtxcli 子进程再退出。
- rtx-proto 的 0412 密码派生在新环境需要修正：非空密码按 **16 字节固定缓冲区**派生，即 `Kpwd = MD5(password + NUL padding to 16B)`；密码 `0` 对应 `MD5("0" + 15×NUL)`。空密码仍为 `MD5("")`。
- 老化进程使用 rtxcli 新增的 `-repeat` 模式：登录一次后长连接高频发送，避免每 3 秒重新登录（登录握手本身约 15 秒）。rtxcli 输出 `SEND text=...`，老化进程据此校验事件前缀。

## 运行

```bash
# 不依赖 RTX Server 在线：T1–T4
GOARCH=386 go test -tags=integration -count=1 -v ./examples/rtx

# 连接真实 RTX Server：追加 T5/T6（默认跳过）
GOCOM_RTX_SERVER=192.168.168.232 GOARCH=386 \
  go test -tags=integration -count=1 -v -run 'TestT5|TestT6' ./examples/rtx

# T9 完整生命周期压力测试（约 130 秒；探测 SDK 应用池上限）
GOCOM_RTX_SERVER=192.168.168.232 GOARCH=386 \
  go test -tags=integration -count=1 -v -timeout 10m -run TestLifecycleStress100 ./examples/rtx

# T10 StartApp 上限对照（约 130 秒；Register 一次 + Start/Stop 循环，验证上限与 Register 无关）
GOCOM_RTX_SERVER=192.168.168.232 GOARCH=386 \
  go test -tags=integration -count=1 -v -timeout 10m -run TestLifecycleCorrect100 ./examples/rtx
```

T6 会用 `GOCOM_RTXCLI` 指定的 rtx-proto 客户端发消息，默认路径：

```
D:/code/rtx/rtx-proto/rtxclient/cmd/rtxcli/rtxcli.exe
```

## 72 小时老化

构建：

```bash
GOARCH=386 go build -o .tmp/rtx-aging.exe ./examples/rtx/cmd/aging
```

启动（会打开一个可见控制台窗口）：

```powershell
Start-Process -FilePath 'D:\code\go\go-com\.tmp\rtx-aging.exe' `
  -ArgumentList @('-duration','72h','-send-every','3s','-reconnect-base','5s','-reconnect-max','60s','-status-every','1m','-log','D:\code\go\go-com\.tmp\rtx-aging-72h-3s.log') `
  -WorkingDirectory 'D:\code\go\go-com' -WindowStyle Normal
```

也可手工命令行启动：

```cmd
cd /d D:\code\go\go-com
.tmp\rtx-aging.exe -duration 72h -send-every 3s -reconnect-base 5s -reconnect-max 60s -status-every 1m -log .tmp\rtx-aging-72h-3s.log
```

T5 可用环境变量：

- `GOCOM_RTX_SERVER`：服务器地址，如 `PVE-RTX2015` 或 `192.168.168.232`
- `GOCOM_RTX_SERVER_PORT`：默认 `8006`
- `GOCOM_RTX_APP_GUID`：默认 SDK 示例 GUID
- `GOCOM_RTX_APP_NAME`：默认 `RTXSTestApp`
- `GOCOM_RTX_FILTER_REQUEST_TYPE`：默认 `Tencent.RTX.IM`
