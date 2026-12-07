# test-com-server 集成测试（S1–S3）

go-ole 官方 test-com-server 的 COMTestConnectionPoint：`QueryValue()→999`、`FireEvent()` 触发 `OnEvent(999)`（DispId=1）。

## 环境现状（2026-12-07）

| 项 | 状态 |
|---|---|
| 源码 | 已克隆到 `%TEMP%/test-com-server`，csproj 改 target 到 `net8.0-windows` 后用 dotnet 8 SDK 编译成功 |
| 产物 | 已放在 `bin/`（x86 与 x64 两版曾编译；当前是 x86） |
| 注册 | `register.py`（HKCU）与 `register_hklm.py`（HKLM）均可注册；HKLM 下 ProgID 解析已成功 |
| **阻塞** | **本机只有 x64 .NET 8 runtime，无 x86 runtime** → x86 comhost 无法加载 CLR → `CreateInstance` 返回 0x80040154「没有注册类」 |
| 备用 | 真实 RTX 组件（`RTXSAPIRootObj.RTXSAPIRootObj`、`rtxserver.rtxobj`）在 **GOARCH=386** 下创建成功——S1 的 go-ole 基础调用目标已由它验证 |

## 解除阻塞的两条路（择一）

1. **安装 .NET 8 x86 runtime**（推荐，最小改动）：下载 `dotnet-runtime-8.0.x-win-x86.exe` 安装；之后 `register_hklm.py install` + `GOARCH=386 go test -tags=integration ./examples/testcomserver`。
2. **换回 .NET Framework 4.0 旧版 + RegAsm**：需要旧版 `TestCOMServer.dll`（v1.0.2 产物无 ConnectionPoint；需从历史 commit 自行用 Framework csc 编译），且本机 csc.exe 被安全策略禁用。

## 已验证事实（无需上述环境）

- `GOARCH=386 go run` 创建 RTX 两个 COM 组件成功 → go-ole 386 基础调用可用（S1 实质目标）。
- amd64 进程创建 RTX 组件失败「没有注册类」→ 32 位约束实证。
- `go test ./...` 单测（HRESULT 分类、DISPPARAMS 逆序）在 386/amd64 双架构全绿。

## 运行

```bash
python register_hklm.py install        # HKLM 注册（comhost 必须）
GOARCH=386 go test -tags=integration -v ./examples/testcomserver
```
