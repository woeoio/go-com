//go:build windows && integration

package rtx

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

func getenvDefault(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// TestT5RegisterAppAgainstRealServer 用真实 RTX Server 验证服务端 SDK 注册链路。
//
// 默认跳过；设置 GOCOM_RTX_SERVER=192.168.168.232（或 PVE-RTX2015）后运行：
//
//	GOARCH=386 GOCOM_RTX_SERVER=192.168.168.232 \
//	  go test -tags=integration -count=1 -v -run TestT5 ./examples/rtx
//
// 端口可用 GOCOM_RTX_SERVER_PORT 覆盖，默认 8006。
func TestT5RegisterAppAgainstRealServer(t *testing.T) {
	server := os.Getenv("GOCOM_RTX_SERVER")
	if server == "" {
		t.Skip("未设置 GOCOM_RTX_SERVER，跳过真实 RTX Server 连接测试")
	}
	port := int32(8006)
	if raw := os.Getenv("GOCOM_RTX_SERVER_PORT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 65535 {
			t.Fatalf("GOCOM_RTX_SERVER_PORT 非法: %q", raw)
		}
		port = int32(n)
	}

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
		{"ServerPort", int16(port)}, // 文档类型是 short
		{"AppGUID", getenvDefault("GOCOM_RTX_APP_GUID", "{9FEF6E5D-136C-4B2C-83A5-25B05FDBAC02}")},
		// RTX Server 会校验应用名；RTXSTestApp 是 SDK 文档的示例名。
		{"AppName", getenvDefault("GOCOM_RTX_APP_NAME", "RTXSTestApp")},
		{"AppPriority", int32(0)},
		{"AppAction", int32(1)}, // AA_COPY
		{"FilterAppName", "all"},
		{"FilterRequestType", getenvDefault("GOCOM_RTX_FILTER_REQUEST_TYPE", "Tencent.RTX.IM")},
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
	t.Logf("T5 已设置 ServerIP=%s ServerPort=%d", server, port)

	iid, err := sink.DiscoverEventIIDFromDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverEventIIDFromDispatch: %v", err)
	}
	infos, err := sink.DiscoverDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverDispatch: %v", err)
	}
	events := make(chan sink.Event, 32)
	handlers := make(map[int32]sink.Handler)
	for _, info := range infos {
		name := strings.ToLower(info.Name)
		if name == "onrecvmessage" || name == "onappstop" {
			handlers[info.DispID] = func(_ context.Context, e sink.Event) error {
				select {
				case events <- e:
				default:
				}
				return nil
			}
		}
	}
	if len(handlers) == 0 {
		t.Fatalf("T5: 未发现可订阅事件: %+v", infos)
	}
	conn, err := sink.Subscribe(sink.Config{
		Dispatch: api,
		EventIID: iid,
		Handlers: handlers,
		Channel:  32,
	})
	if err != nil {
		t.Fatalf("sink.Subscribe: %v", err)
	}
	defer conn.Close()

	regV, err := oleutil.CallMethod(api, "RegisterApp")
	if err != nil {
		t.Fatalf("RegisterApp 连接 RTX Server 失败（ServerIP=%s:%d）: %v", server, port, err)
	}
	regV.Clear()
	t.Logf("T5 PASS: RegisterApp 成功，已连接 RTX Server %s:%d", server, port)

	registered := true
	defer func() {
		if registered {
			if unregV, unregErr := oleutil.CallMethod(api, "UnRegisterApp"); unregErr == nil {
				unregV.Clear()
			} else {
				t.Logf("UnRegisterApp 清理失败: %v", unregErr)
			}
		}
	}()

	// 不主动发消息；这里只确认真实注册期间事件泵稳定，OnRecvMessage 需客户端实际发消息触发。
	time.Sleep(200 * time.Millisecond)
	unregV, err := oleutil.CallMethod(api, "UnRegisterApp")
	if err != nil {
		t.Fatalf("UnRegisterApp: %v", err)
	}
	unregV.Clear()
	registered = false

	select {
	case e := <-events:
		t.Logf("T5 收到事件: DispID=%d Name=%s Args=%+v", e.DispID, e.Name, e.Args)
	default:
		t.Log("T5 未收到事件（符合预期：未从 RTX 客户端发送消息）")
	}
	t.Log("T5 PASS: 真实 RTX Server 注册/注销完成")
}
