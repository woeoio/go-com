# test-com-server 集成测试（S1–S3）

go-ole 官方 test-com-server 的 COMTestConnectionPoint：`QueryValue()→999`，`FireEvent()` 触发 `OnEvent(999)`（DispId=1）。

## 环境现状（2026-12-07，已解除阻塞）

| 项 | 状态 |
|---|---|
| 源码 | 已克隆到 `%TEMP%/test-com-server`，csproj 改 target 到 `net8.0-windows` 后用 dotnet 8 SDK 编译成功 |
| 产物 | 已放在 `bin/`（x86 comhost，PE Machine=0x14c） |
| .NET Runtime | **x86 8.0.34 已安装**（`C:\Program Files (x86)\dotnet\shared\Microsoft.NETCore.App\8.0.34`）；`runtimeconfig.json` 只引用 `Microsoft.NETCore.App`，Runtime 足够，不需要 Desktop Runtime |
| 注册 | `register_hklm.py install` 写 HKLM 的 **32 位注册表视图**（`KEY_WOW64_32KEY`），否则 386 客户端仍报 `0x80040154` |
| 集成测试 | `GOARCH=386 go test -tags=integration -v ./examples/testcomserver` **全绿** |

## 本次解除阻塞时修掉的坑

1. **注册表视图**：x86 comhost 必须由 32 位 COM 客户端加载，CLSID/InprocServer32 只在 64 位视图下注册会报「没有注册类」。`register_hklm.py` 已改用 `CreateKeyEx/DeleteKeyEx + KEY_WOW64_32KEY`。
2. **S_FALSE 识别**：go-ole v1.3.0 的 `CoInitializeEx` 已初始化返回 `*ole.OleError{Code:1}`，`Error()` 文本是「函数不正确。」；`sink` 的 `coInitSFalse` 同时识别 `comerr.Error`、`OleError.Code()==1` 和字符串。
3. **386 回调签名**：`syscall.NewCallback` 在 386 下不接受 slice 参数；`dispGetIDsOfNames` 改为原生指针+计数，回调内用 `unsafe.Slice` 还原。`dispInvoke` 的 LCID/argErr 也对齐为 `uint32`。
4. **Close 幂等**：`pump` 原先也 `close(c.done)`，与 `Conn.Close` 重复关闭导致 panic；现由 `Close` 独占关闭。
5. **VARIANT 类型**：386 下 `VT_I4` 解成 `int32`，`callQueryValue` 统一收敛到 `int64`。
6. **事件 IID 发现**：comhost 没注册 TypeLib，`IProvideClassInfo.GetClassInfo` 报 `0x80131045`；改走 `IConnectionPointContainer.EnumConnectionPoints` 直接取 IID，不依赖 TypeLib。go-ole v1.3.0 的 `GetConnectionInterface` 声明/实现有误，本项目自己走 vtable。
7. **Discover 生命周期**：`Discover`/`DiscoverEventIID` 只在自己成功 `CoInitializeEx`（S_OK）时 `CoUninitialize`，避免把调用方已初始化的 STA 关掉。

## 已验证事实

- `TestS1Connect`：`QueryValue()=999`。
- `TestS1RTXFallback`：RTX 服务端 SDK 根对象在 386 下创建成功。
- `TestS2`（含在 S1 用例中）：连接点自动发现 EventIID=`{A1B2C3D4-3333-3333-3333-00000000000F}`，与源码常量一致。
- `TestS3OnEvent`：`sink.Subscribe` + `FireEvent()` 收到 `OnEvent(999)`，`DispID=1`，`VType=3`（VT_I4），参数自然序正确。
- `go test ./...` 与 `go vet ./...` 在 amd64 / 386 双架构全绿。

## 运行

```bash
python register_hklm.py install        # HKLM 32 位视图注册（comhost 必须）
GOARCH=386 go test -tags=integration -count=1 -v ./examples/testcomserver
```

卸载注册：

```bash
python register_hklm.py uninstall
```

## 72h 长稳进程（test-com-server 侧）

`cmd/aging` 是干净环境侧的长稳程序，与 `examples/rtx/cmd/aging` 配对，覆盖 010 规划里"两组件各跑 72h"的 test-com-server 一半。

**和 RTX 侧的三个差异**（别照抄 RTX 那套）：

1. 事件靠自己调 `FireEvent()` 触发，不需要 rtxcli 子进程 / 网络 / `RegisterApp`。
2. `OnEvent` 是**同 STA 同线程同步回调**（见 `s2_event_test.go`），不走跨 apartment 消息队列，**不需要 `PumpSTA()`**；只有跨 apartment 投递的组件（如 RTX）才需要泵。
3. 没有服务端注册持久化问题，`Close`/`Subscribe` 不产生僵尸注册记录。

构建（必须 386，comhost 是 x86 + 32 位注册视图）：

```bash
GOARCH=386 go build -o .tmp/testcom-aging.exe ./examples/testcomserver/cmd/aging
```

手动启动：双击 `D:/code/go/go-com/.tmp/run-testcom-aging-72h.bat`。默认 72h、每 3s 一次 `FireEvent()`、30 分钟重订阅一次、1 分钟状态输出；参数可直接跟在 bat 后面透传，例如：

```bat
run-testcom-aging-72h.bat -duration 30s -fire-every 1s -resubscribe-every 3s -status-every 3s
```

日志三份：bat stdout → `testcom-aging-72h.log`、stderr → `testcom-aging-stderr.log`（崩了有堆栈）、程序自带 `-log` → `.tmp/testcom-aging-<时间戳>.log`。

冒烟验证（2026-12-08）：12s / fire 1s / resub 3s 跑通，`fired=12 received=11`（重订阅窗口期丢帧属正常）、goroutine 稳定 3、heap 0.2→0.3MB、backlog 0、退出码 0。校验逻辑：`OnEvent` 参数必须 == 999，否则 FATAL 退出。
