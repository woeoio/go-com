//go:build windows && integration

package rtx

import (
	"context"
	"runtime"
	"testing"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

// TestResubProbe 是重订阅回归用例，覆盖 72h 老化进程在 30 分钟重订阅时
// 踩到的所有权 bug：cfg.Dispatch 借出的对象曾被 Close 误释放，导致第二次
// Subscribe 时 QueryInterface(IConnectionPointContainer) 报 E_NOINTERFACE。
// A: 同一 api 连续 Subscribe/Close/Subscribe，不碰 RegisterApp/StopApp。
// B: StopApp/UnRegisterApp 后再重新 Subscribe。
func TestResubProbe(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if hr != nil {
		t.Fatalf("CoInitializeEx: %v", hr)
	}
	defer ole.CoUninitialize()

	rootUnk, err := oleutil.CreateObject("RTXSAPIRootObj.RTXSAPIRootObj")
	if err != nil {
		t.Fatal(err)
	}
	root, _ := rootUnk.QueryInterface(ole.IID_IDispatch)
	v, err := oleutil.CallMethod(root, "CreateAPIObj")
	if err != nil {
		t.Fatal(err)
	}
	api := v.ToIDispatch()
	api.AddRef()
	v.Clear()

	iid, err := sink.DiscoverEventIIDFromDispatch(api)
	if err != nil {
		t.Fatalf("discover iid: %v", err)
	}
	infos, err := sink.DiscoverDispatch(api)
	if err != nil {
		t.Fatalf("discover disp: %v", err)
	}
	t.Logf("IID=%s events=%+v", iid, infos)

	handlers := map[int32]sink.Handler{}
	for _, info := range infos {
		handlers[info.DispID] = func(context.Context, sink.Event) error { return nil }
	}
	cfg := sink.Config{Dispatch: api, EventIID: iid, Handlers: handlers, Channel: 16}

	c1, err := sink.Subscribe(cfg)
	if err != nil {
		t.Fatalf("A subscribe#1: %v", err)
	}
	t.Log("A subscribe#1 OK")
	if err := c1.Close(); err != nil {
		t.Logf("A close#1: %v", err)
	}
	t.Log("A close#1 OK")

	c2, err := sink.Subscribe(cfg)
	if err != nil {
		t.Fatalf("A subscribe#2 (no StopApp): %v", err)
	}
	t.Log("A subscribe#2 OK — sink 库可重复订阅")
	c2.Close()

	// B：StopApp/UnRegisterApp 后再订阅
	props := map[string]interface{}{
		"ServerIP": "192.168.168.232", "ServerPort": int16(8006),
		"AppGUID": "{9FEF6E5D-136C-4B2C-83A5-25B05FDBAC02}", "AppName": "RTXSTestApp",
		"AppPriority": int32(0), "AppAction": int32(1),
		"FilterAppName": "All", "FilterRequestType": "Tencent.RTX.IM",
		"FilterResponseType": "none", "FilterSender": "anyone", "FilterReceiver": "anyone",
		"FilterReceiverState": "anystate", "FilterKey": "",
	}
	for k, val := range props {
		if _, e := oleutil.PutProperty(api, k, val); e != nil {
			t.Fatalf("Put %s: %v", k, e)
		}
	}
	if rv, e := oleutil.CallMethod(api, "RegisterApp"); e == nil {
		rv.Clear()
	} else {
		t.Fatalf("RegisterApp: %v", e)
	}
	if rv, e := oleutil.CallMethod(api, "StartApp", "", int32(4)); e == nil {
		rv.Clear()
	} else {
		t.Fatalf("StartApp: %v", e)
	}
	if rv, e := oleutil.CallMethod(api, "StopApp"); e == nil {
		rv.Clear()
	}
	if rv, e := oleutil.CallMethod(api, "UnRegisterApp"); e == nil {
		rv.Clear()
	}

	c3, err := sink.Subscribe(cfg)
	if err != nil {
		t.Fatalf("B subscribe after StopApp/UnRegisterApp: %v", err)
	}
	t.Log("B subscribe OK")
	c3.Close()
}
