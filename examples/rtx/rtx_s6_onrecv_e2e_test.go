//go:build windows && integration

package rtx

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

const defaultRTXCli = `D:/code/rtx/rtx-proto/rtxclient/cmd/rtxcli/rtxcli.exe`

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// TestT6OnRecvMessageE2E 用 rtx-proto 的纯协议客户端触发真实 IM，
// 验证 go-com sink 能收到 RTXSAPIObj 的 OnRecvMessage 并解析消息对象。
//
// 运行：
//
//	GOCOM_RTX_SERVER=192.168.168.232 GOARCH=386 \
//	  go test -tags=integration -count=1 -v -run TestT6 ./examples/rtx
//
// 需要 RTX Server 在线，账号 dong/dzh 密码 0（rtx-proto 已支持固定 16B 密码缓冲区派生）。
func TestT6OnRecvMessageE2E(t *testing.T) {
	server := os.Getenv("GOCOM_RTX_SERVER")
	if server == "" {
		t.Skip("未设置 GOCOM_RTX_SERVER，跳过 OnRecvMessage 端到端测试")
	}
	rtxCli := envOr("GOCOM_RTXCLI", defaultRTXCli)
	if _, err := os.Stat(rtxCli); err != nil {
		t.Fatalf("找不到 rtxcli: %s: %v", rtxCli, err)
	}
	loginUser := envOr("GOCOM_RTX_E2E_USER", "Dong")
	loginPwd := envOr("GOCOM_RTX_E2E_PASSWORD", "0")
	receiver := envOr("GOCOM_RTX_E2E_RECEIVER", "dzh")
	addr := envOr("GOCOM_RTX_PROTO_ADDR", "192.168.168.232:8000")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	ownsCOM, err := initSTA()
	if err != nil {
		t.Skipf("COM 初始化失败: %v", err)
	}
	if ownsCOM {
		defer ole.CoUninitialize()
	}

	rootUnk, err := oleutil.CreateObject(rtxRootProgID)
	if err != nil {
		t.Skipf("RTXSAPILib 未注册或位数不匹配（需 GOARCH=386）: %v", err)
	}
	defer rootUnk.Release()
	root, err := rootUnk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		t.Fatalf("QueryInterface IDispatch: %v", err)
	}
	defer root.Release()

	v, err := oleutil.CallMethod(root, "CreateAPIObj")
	if err != nil {
		t.Fatalf("CreateAPIObj: %v", err)
	}
	api := v.ToIDispatch()
	if api == nil {
		v.Clear()
		t.Fatalf("CreateAPIObj 未返回 IDispatch, VType=%d", v.VT)
	}
	api.AddRef()
	v.Clear()
	defer api.Release()

	props := []struct {
		name string
		val  interface{}
	}{
		{"ServerIP", server},
		{"ServerPort", int16(8006)},
		{"AppGUID", "{9FEF6E5D-136C-4B2C-83A5-25B05FDBAC02}"},
		{"AppName", "RTXSTestApp"},
		{"AppPriority", int32(0)},
		{"AppAction", int32(1)}, // AA_COPY：不吞掉原消息，应用只拿副本
		{"FilterAppName", "all"},
		{"FilterRequestType", "Tencent.RTX.IM"},
		{"FilterResponseType", "none"},
		{"FilterSender", "anyone"},
		{"FilterReceiver", "anyone"},
		{"FilterReceiverState", "anystate"},
		{"FilterKey", ""},
	}
	for _, p := range props {
		if _, err := oleutil.PutProperty(api, p.name, p.val); err != nil {
			t.Fatalf("PutProperty(%s): %v", p.name, err)
		}
	}

	infos, err := sink.DiscoverDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverDispatch: %v", err)
	}
	onRecvDispID := int32(0)
	for _, info := range infos {
		if strings.EqualFold(info.Name, "OnRecvMessage") {
			onRecvDispID = info.DispID
			break
		}
	}
	if onRecvDispID == 0 {
		t.Fatalf("未发现 OnRecvMessage DISPID: %+v", infos)
	}

	events := make(chan sink.Event, 16)
	handlers := make(map[int32]sink.Handler, len(infos))
	for _, info := range infos {
		handlers[info.DispID] = func(_ context.Context, e sink.Event) error {
			// sink.convertArgs 已对接口参数 AddRef，测试 goroutine 解析后负责 Release。
			select {
			case events <- e:
			default:
			}
			return nil
		}
	}
	conn, err := sink.Subscribe(sink.Config{
		Dispatch: api,
		Handlers: handlers,
		Channel:  16,
	})
	if err != nil {
		t.Fatalf("sink.Subscribe: %v", err)
	}

	started, registered := false, false
	cmdCtx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		if started {
			if rv, e := oleutil.CallMethod(api, "StopApp"); e == nil {
				rv.Clear()
			} else {
				t.Logf("StopApp 清理失败: %v", e)
			}
		}
		if registered {
			if rv, e := oleutil.CallMethod(api, "UnRegisterApp"); e == nil {
				rv.Clear()
			} else {
				t.Logf("UnRegisterApp 清理失败: %v", e)
			}
		}
		_ = conn.Close()
	}()

	if rv, err := oleutil.CallMethod(api, "RegisterApp"); err != nil {
		t.Fatalf("RegisterApp: %v", err)
	} else {
		rv.Clear()
		registered = true
	}
	if rv, err := oleutil.CallMethod(api, "StartApp", "", int32(4)); err != nil {
		t.Fatalf("StartApp: %v", err)
	} else {
		rv.Clear()
		started = true
	}
	t.Logf("T6 已注册并启动应用，Server=%s:%d，等待 rtxcli 触发消息", server, 8006)

	text := fmt.Sprintf("GOCON-E2E-%d", time.Now().UnixNano())
	args := []string{
		"-addr", addr,
		"-user", loginUser,
		"-password", loginPwd,
		"-to", receiver,
		"-text", text,
		"-wait", "3",
	}
	outCh := make(chan struct {
		out []byte
		err error
	}, 1)
	go func() {
		cmd := exec.CommandContext(cmdCtx, rtxCli, args...)
		cmd.Dir = filepath.Dir(rtxCli)
		out, err := cmd.CombinedOutput()
		outCh <- struct {
			out []byte
			err error
		}{out: out, err: err}
	}()

	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	pump := time.NewTicker(time.Millisecond)
	defer pump.Stop()
	outDone := false
waitLoop:
	for {
		select {
		case <-pump.C:
			// RTXSAPIObj 的事件经 STA 消息队列投递，必须在创建/订阅的线程上泵消息。
			sink.PumpSTA()
		case e := <-events:
			if e.DispID != onRecvDispID || !strings.EqualFold(e.Name, "OnRecvMessage") {
				t.Logf("忽略事件: DispID=%d Name=%s Args=%d", e.DispID, e.Name, len(e.Args))
				continue
			}
			if len(e.Args) == 0 {
				t.Fatal("OnRecvMessage 没有参数")
			}
			msg, ok := e.Args[0].Value.(*ole.IDispatch)
			if !ok || msg == nil {
				t.Fatalf("OnRecvMessage 参数不是 IDispatch: VType=%d Value=%T", e.Args[0].VType, e.Args[0].Value)
			}
			defer msg.Release()

			fields := map[string]string{}
			for _, name := range []string{"Sender", "Content", "Receivers", "MsgType"} {
				val, err := oleutil.GetProperty(msg, name)
				if err != nil {
					t.Errorf("GetProperty(%s): %v", name, err)
					continue
				}
				fields[name] = variantText(val.Value())
				val.Clear()
			}
			t.Logf("T6 OnRecvMessage: %+v", fields)

			if !strings.Contains(fields["Content"], text) {
				t.Errorf("Content 不含探针文本 %q: %q", text, fields["Content"])
			}
			if fields["Sender"] == "" {
				t.Error("Sender 为空")
			}
			if !strings.Contains(strings.ToLower(fields["Receivers"]), strings.ToLower(receiver)) {
				t.Errorf("Receivers 不含 %q: %q", receiver, fields["Receivers"])
			}
			t.Log("T6 PASS: OnRecvMessage 端到端收到并解析成功")
			break waitLoop

		case res := <-outCh:
			outDone = true
			outCh = nil
			t.Logf("rtxcli 已退出 err=%v，继续等待可能的延迟事件", res.err)
			t.Logf("rtxcli 输出尾部:\n%s", tail(string(res.out), 20))

		case <-deadline.C:
			t.Fatal("超时：30s 内未收到 OnRecvMessage")
		}
	}

	if !outDone {
		select {
		case res := <-outCh:
			if res.err != nil {
				t.Logf("rtxcli 退出状态: err=%v", res.err)
			}
		case <-time.After(10 * time.Second):
			t.Log("rtxcli 仍在运行，清理阶段会终止它")
		}
	}

}

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(parts) <= lines {
		return s
	}
	return strings.Join(parts[len(parts)-lines:], "\n")
}
