//go:build windows && integration

package rtx

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

const (
	// lifecycleTestGUID 是本压力测试的专用新 GUID（与 aging/示例 GUID 隔离）。
	// 反复 Register/UnRegister 会在 RTX Server 留下注册记录，用专用 GUID 避免污染其他测试。
	lifecycleTestGUID = "{0B433F7B-E1B1-4B81-A5DE-7F97B81E0C58}"

	lifecycleDispEException = 0x80020009

	// errAppPoolFull 是 SDK 进程内应用池耗尽（-17714 "应用SDK:可以支持的应用已满"）。
	// RegisterApp 每轮往 SDK 进程内应用表加一条，StopApp 并不释放该槽位；
	// 累积到约 64 个后 StartApp 报此错。这是 SDK 设计上限，不是 go-com 泄漏。
	errAppPoolFull = -17714
)

// lifecycleHResult 从 error 提取 SDK 真实错误码。
// go-ole 对 IDispatch::Invoke 异常返回 OleError{hr=DISP_E_EXCEPTION,
// subError=ole.EXCEPINFO(值类型)}，真正的 SDK 码在 EXCEPINFO.SCODE()。
func lifecycleHResult(err error) (int32, bool) {
	if err == nil {
		return 0, false
	}
	var oe *ole.OleError
	if errors.As(err, &oe) {
		code := uint32(oe.Code())
		if code == lifecycleDispEException {
			if ei, ok := oe.SubError().(ole.EXCEPINFO); ok {
				return int32(ei.SCODE()), true
			}
		}
		return int32(code), true
	}
	return 0, false
}

func lifecycleErrDesc(op string, err error) string {
	if code, ok := lifecycleHResult(err); ok {
		// 用 strconv.Itoa：T7 的 itoa 不支持负数，SDK 码（如 -17714）会变空串。
		return op + ": " + err.Error() + " (hresult=" + strconv.Itoa(int(code)) + ")"
	}
	return op + ": " + err.Error()
}

// TestLifecycleStress100 用同一个新 GUID 反复跑完整的 SDK 生命周期，最多 100 轮：
//
//	RegisterApp → StartApp → Subscribe → Close(退订) → StopApp → UnRegisterApp
//
// 目标：
//  1. 无泄漏：goroutine 回落、heap 增长有界、sink 连接点引用计数不泄漏；
//  2. 探测 SDK 边界：RegisterApp 每轮往 SDK 进程内应用表加槽位，StopApp 不释放，
//     累积到约 64 个后 StartApp 报 -17714"应用已满"。这是 SDK 设计上限（印证
//     VB6 注释"应用爆满"），测试识别此码后优雅停止并记录，不视为 go-com 缺陷。
//     其他任何错误仍 FAIL。
//
// 实测（2026-12-08）：前 64 轮 goroutine 2→2、heap 0.27→0.29MB 无泄漏，
// 第 65 轮触及 SDK 应用池上限。正式项目据此结论：注册一次、反复 StartApp，
// 绝不可在进程内反复 RegisterApp。
//
// 与 T7（只 Subscribe/Close，不依赖 Server）不同，本用例连真实 RTX Server，
// 覆盖 SDK 注册层。默认跳过；需设置：
//
//	GOARCH=386 GOCOM_RTX_SERVER=192.168.168.232 \
//	  go test -tags=integration -count=1 -v -run TestLifecycleStress100 ./examples/rtx
//
// 端口可用 GOCOM_RTX_SERVER_PORT 覆盖，GUID 可用 GOCOM_RTX_LIFECYCLE_GUID 覆盖。
//
// 注意：EventIID / DISP-ID 在循环外只发现一次并缓存——反复 UnRegisterApp 后
// ITypeLib 会失效（0x800401FD），每轮重新发现必然失败。这正是此前踩过的坑。
func TestLifecycleStress100(t *testing.T) {
	const iterations = 100

	server := os.Getenv("GOCOM_RTX_SERVER")
	if server == "" {
		t.Skip("未设置 GOCOM_RTX_SERVER，跳过真实 Server 生命周期压力测试")
	}
	port := int32(8006)
	if raw := os.Getenv("GOCOM_RTX_SERVER_PORT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 65535 {
			t.Fatalf("GOCOM_RTX_SERVER_PORT 非法: %q", raw)
		}
		port = int32(n)
	}
	guid := getenvDefault("GOCOM_RTX_LIFECYCLE_GUID", lifecycleTestGUID)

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
		{"ServerPort", int16(port)}, // 文档类型 short，必须 int16
		{"AppGUID", guid},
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

	// —— 循环外一次性发现事件元数据（关键：不可每轮重发现）——
	eventIID, err := sink.DiscoverEventIIDFromDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverEventIIDFromDispatch: %v", err)
	}
	infos, err := sink.DiscoverDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverDispatch: %v", err)
	}
	wanted := map[string]int32{"OnRecvMessage": 1, "OnAppStop": 2}
	handlers := make(map[int32]sink.Handler)
	for name, wantDispID := range wanted {
		for _, info := range infos {
			if strings.EqualFold(info.Name, name) && info.DispID == wantDispID {
				handlers[info.DispID] = func(context.Context, sink.Event) error { return nil }
				break
			}
		}
	}
	if len(handlers) == 0 {
		t.Fatalf("未发现可订阅事件: %+v", infos)
	}
	cfg := sink.Config{Dispatch: api, EventIID: eventIID, Handlers: handlers, Channel: 16}
	t.Logf("生命周期压力测试: server=%s:%d guid=%s events=%d", server, port, guid, len(handlers))

	sample := func(label string) (goroutines int, heapMB float64) {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		goroutines = runtime.NumGoroutine()
		heapMB = float64(ms.HeapAlloc) / (1 << 20)
		t.Logf("sample %-10s goroutines=%d heapAlloc=%.2fMB", label, goroutines, heapMB)
		return
	}

	baseGoroutines, baseHeap := sample("baseline")
	maxGoroutines := baseGoroutines

	// 每轮的状态跟踪，供 defer 兜底清理（中途 Fatal 时不留服务端残留）。
	registered, started, subscribed := false, false, false
	var conn *sink.Conn
	defer func() {
		if subscribed && conn != nil {
			_ = conn.Close()
		}
		if started {
			if rv, e := oleutil.CallMethod(api, "StopApp"); e == nil {
				rv.Clear()
			}
		}
		if registered {
			if rv, e := oleutil.CallMethod(api, "UnRegisterApp"); e == nil {
				rv.Clear()
			}
		}
	}()

	reachedPoolLimit := false
	poolLimitRound := 0
	for i := 0; i < iterations; i++ {
		round := i + 1

		// 1) 注册
		if rv, e := oleutil.CallMethod(api, "RegisterApp"); e != nil {
			t.Fatalf("第 %d 轮 RegisterApp 失败: %s", round, lifecycleErrDesc("RegisterApp", e))
		} else {
			rv.Clear()
			registered = true
		}

		// 2) 启动
		if rv, e := oleutil.CallMethod(api, "StartApp", "", int32(4)); e != nil {
			// SDK 进程内应用池上限（约 64）是已知设计边界，不是 go-com 缺陷。
			// 达到此边界即停止循环并记录；其他任何 StartApp 错误仍视为失败。
			if code, ok := lifecycleHResult(e); ok && int64(code) == errAppPoolFull {
				t.Logf("第 %d 轮 StartApp 触及 SDK 应用池上限 (-17714 应用已满)：这是 SDK 设计上限，非泄漏。停止压力循环。", round)
				reachedPoolLimit, poolLimitRound = true, round
				rv.Clear()
				break
			}
			t.Fatalf("第 %d 轮 StartApp 失败: %s", round, lifecycleErrDesc("StartApp", e))
		} else {
			rv.Clear()
			started = true
		}

		// 3) 订阅（本地 COM 连接点操作，呼应 T7 的订阅压力面）
		c, err := sink.Subscribe(cfg)
		if err != nil {
			t.Fatalf("第 %d 轮 Subscribe 失败: %v（若 E_NOINTERFACE 检查 ownsDisp 回归）", round, err)
		}
		if !c.Running() {
			c.Close()
			t.Fatalf("第 %d 轮 Subscribe 后 Conn 非运行态", round)
		}
		conn, subscribed = c, true

		// 4) 退订
		if err := conn.Close(); err != nil {
			t.Fatalf("第 %d 轮 Close 失败: %v", round, err)
		}
		subscribed = false
		conn = nil

		// 5) 停止
		if rv, e := oleutil.CallMethod(api, "StopApp"); e != nil {
			t.Fatalf("第 %d 轮 StopApp 失败: %s", round, lifecycleErrDesc("StopApp", e))
		} else {
			rv.Clear()
			started = false
		}

		// 6) 反注册
		if rv, e := oleutil.CallMethod(api, "UnRegisterApp"); e != nil {
			t.Fatalf("第 %d 轮 UnRegisterApp 失败: %s", round, lifecycleErrDesc("UnRegisterApp", e))
		} else {
			rv.Clear()
			registered = false
		}

		if round%20 == 0 {
			g, _ := sample("after " + itoa(round))
			if g > maxGoroutines {
				maxGoroutines = g
			}
		}
	}

	endGoroutines, endHeap := sample("final")

	if endGoroutines > baseGoroutines+2 {
		t.Errorf("goroutine 泄漏：baseline=%d final=%d（阈值 +2）", baseGoroutines, endGoroutines)
	}
	if growth := endHeap - baseHeap; growth > 8 {
		t.Errorf("内存增长过大：baseline=%.2fMB final=%.2fMB growth=%.2fMB（阈值 8MB）", baseHeap, endHeap, growth)
	}
	if maxGoroutines > baseGoroutines+4 {
		t.Errorf("goroutine 峰值过高：baseline=%d peak=%d", baseGoroutines, maxGoroutines)
	}

	if reachedPoolLimit {
		t.Logf("PASS(探测到 SDK 边界): 完成 %d 轮完整生命周期后，第 %d 轮 StartApp 触及 SDK 应用池上限（约 64，进程内状态累积，非泄漏）。goroutines %d→%d (peak %d)，heap %.2f→%.2fMB 稳定无泄漏。",
			poolLimitRound-1, poolLimitRound, baseGoroutines, endGoroutines, maxGoroutines, baseHeap, endHeap)
	} else {
		t.Logf("PASS: %d 轮完整生命周期（Register→Start→Subscribe→Close→Stop→UnRegister）全部成功，goroutines %d→%d (peak %d)，heap %.2f→%.2fMB",
			iterations, baseGoroutines, endGoroutines, maxGoroutines, baseHeap, endHeap)
	}
}
