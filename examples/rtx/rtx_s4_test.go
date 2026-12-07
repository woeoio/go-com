//go:build windows && integration

package rtx

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

const rtxRootProgID = "RTXSAPIRootObj.RTXSAPIRootObj"

func initSTA() (bool, error) {
	hr := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if hr == nil {
		return true, nil
	}
	if e, ok := hr.(*ole.OleError); ok && e.Code() == 1 {
		return false, nil
	}
	if hr.Error() == "S_FALSE" {
		return false, nil
	}
	return false, hr
}

func variantText(v interface{}) string {
	switch n := v.(type) {
	case nil:
		return ""
	case string:
		return n
	case int32:
		return fmt.Sprintf("%d", n)
	case int64:
		return fmt.Sprintf("%d", n)
	case int:
		return fmt.Sprintf("%d", n)
	default:
		return fmt.Sprintf("%v", n)
	}
}

// TestT1T2T3RTXAPIObj 验证 010 文档的 S4 T1–T3：
// T1 根对象创建、T2 CreateAPIObj + 属性读写、T3 事件接口/DISPID 自动发现。
func TestT1T2T3RTXAPIObj(t *testing.T) {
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
	t.Log("T1 PASS: RTXSAPIRootObj.RTXSAPIRootObj 创建成功")

	v, err := oleutil.CallMethod(root, "CreateAPIObj")
	if err != nil {
		t.Fatalf("CreateAPIObj: %v", err)
	}
	api := v.ToIDispatch()
	if api == nil {
		v.Clear()
		t.Fatalf("CreateAPIObj 未返回 IDispatch, VType=%d", v.VT)
	}
	api.AddRef() // 从 VARIANT 接管引用后再 Clear
	v.Clear()
	defer api.Release()
	t.Log("T2 PASS: CreateAPIObj 返回 IDispatch")

	// 只设置/回读属性，不调用 RegisterApp，因此不依赖 RTX Server 在线。
	props := []struct {
		name string
		val  interface{}
		want string
	}{
		{"ServerIP", "127.0.0.1", "127.0.0.1"},
		{"ServerPort", int32(8006), "8006"},
		{"AppGUID", "{9FEF6E5D-136C-4B2C-83A5-25B05FDBAC02}", "{9FEF6E5D-136C-4B2C-83A5-25B05FDBAC02}"},
		{"AppName", "go-com-s4-test", "go-com-s4-test"},
	}
	for _, p := range props {
		if _, err := oleutil.PutProperty(api, p.name, p.val); err != nil {
			t.Fatalf("PutProperty(%s): %v", p.name, err)
		}
		gotV, err := oleutil.GetProperty(api, p.name)
		if err != nil {
			t.Fatalf("GetProperty(%s): %v", p.name, err)
		}
		got := variantText(gotV.Value())
		gotV.Clear()
		if !strings.EqualFold(got, p.want) {
			t.Errorf("%s = %q, want %q", p.name, got, p.want)
		}
	}
	t.Log("T2 PASS: ServerIP/ServerPort/AppGUID/AppName 读写一致")

	iid, err := sink.DiscoverEventIIDFromDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverEventIIDFromDispatch: %v", err)
	}
	infos, err := sink.DiscoverDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverDispatch: %v", err)
	}
	t.Logf("T3 PASS: EventIID=%s, events=%+v", iid, infos)
	if iid == "" {
		t.Fatal("T3: EventIID 为空")
	}
	wantEvents := map[string]int32{
		"OnRecvMessage": 1,
		"OnAppStop":     2,
	}
	for name, wantDispID := range wantEvents {
		found := false
		for _, info := range infos {
			if strings.EqualFold(info.Name, name) && info.DispID == wantDispID {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("T3: 未发现事件 %s/DispID=%d，实际 events=%+v", name, wantDispID, infos)
		}
	}

	// T4 前置：用发现的 IID 真做一次 Advise/Unadvise，验证 IID 不是误读。
	conn, err := sink.Subscribe(sink.Config{
		Dispatch: api,
		EventIID: iid,
		Handlers: map[int32]sink.Handler{
			1: func(context.Context, sink.Event) error { return nil },
		},
	})
	if err != nil {
		t.Fatalf("T4 Advise 失败（EventIID 可能有误）: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("T4 Unadvise 失败: %v", err)
	}
	t.Log("T4 PASS: 发现的 EventIID 可成功 Advise/Unadvise")
}
