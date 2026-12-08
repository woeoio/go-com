//go:build windows && integration

package rtx

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

const lifecycleCorrectGUID = "{216DB2B3-6337-48A9-8DBA-5B9DB53AD333}"

// TestLifecycleCorrect100 是 T9（完整生命周期压力测试）的**正面对照**，
// 但结论出乎意料——它揭示了比 T9 更深层的 SDK 限制。
//
// 原假设：T9 第 65 轮"应用已满"是因为反复 RegisterApp 占槽位；
// 正确模式（Register 一次 + 反复 Start/Stop）应该能跑满 100 轮。
//
// 实测（2026-12-08）推翻原假设：
//
//	正确模式同样在第 65 轮撞 -17714。三个对照实验定位到真正规律：
//	  实验1 纯 SDK（Register 一次 + Start/Stop，无 sink）→ 同样第 65 轮满
//	  实验2 同进程新建 APIObj（同 GUID）→ 第 1 轮就满
//	  实验3 全新 GUID（同进程/新进程）→ 仍第 65 轮满
//	结论：这是 SDK DLL 进程内的全局计数器——本进程 StartApp 累计约 64 次封顶，
//	进程内跨 APIObj、跨 GUID 共享，StopApp/UnRegisterApp 均不释放；但进程退出即归零，
//	新进程用同一个 GUID 立刻可从 0 开始（清空验证：撞满后 0 秒起新进程同 GUID 跑 5 轮全过）。
//	非服务端僵尸注册、非 TTL 过期。
//
// 因此本测试定位为"探测 StartApp 进程级累计上限 + 验证上限内无泄漏"：
//   - 循环跑 Start/Stop，触及 -17714 即记录边界并停止（已知 SDK 限制，非 go-com 缺陷）；
//   - 期间同时做 Subscribe/Close，证明上限与 sink 无关（实验1 纯 SDK 同样撞墙）；
//   - 判据：上限内 goroutine/heap 无泄漏；其他任何错误 FAIL。
//
// 对正式项目的硬约束（比"注册持久化"更深一层）：
//
//	**长驻进程的 StartApp 累计次数不可超过约 64 次**，包括 OnAppStop 重连触发的
//	StartApp。设"重连次数上限（如 32）+ 到限主动退出由守护拉起"，重启后计数器归零、
//	同一 GUID 立即可用（不是永久失效，是到点必须重启的运维约束）。
//
// 运行：
//
//	GOARCH=386 GOCOM_RTX_SERVER=192.168.168.232 \
//	  go test -tags=integration -count=1 -v -timeout 10m -run TestLifecycleCorrect100 ./examples/rtx
func TestLifecycleCorrect100(t *testing.T) {
	const maxRounds = 100

	server := os.Getenv("GOCOM_RTX_SERVER")
	if server == "" {
		t.Skip("未设置 GOCOM_RTX_SERVER，跳过真实 Server 正确模式对照测试")
	}
	port := int32(8006)
	if raw := os.Getenv("GOCOM_RTX_SERVER_PORT"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 65535 {
			t.Fatalf("GOCOM_RTX_SERVER_PORT 非法: %q", raw)
		}
		port = int32(n)
	}
	guid := getenvDefault("GOCOM_RTX_LIFECYCLE_CORRECT_GUID", lifecycleCorrectGUID)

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
		{"ServerPort", int16(port)},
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

	// 事件元数据只发现一次（全程复用）。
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
	t.Logf("正确模式对照: server=%s:%d guid=%s events=%d", server, port, guid, len(handlers))

	sample := func(label string) (goroutines int, heapMB float64) {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		goroutines = runtime.NumGoroutine()
		heapMB = float64(ms.HeapAlloc) / (1 << 20)
		t.Logf("sample %-10s goroutines=%d heapAlloc=%.2fMB", label, goroutines, heapMB)
		return
	}

	// —— 注册一次（全程唯一一次 RegisterApp）——
	if rv, e := oleutil.CallMethod(api, "RegisterApp"); e != nil {
		t.Fatalf("RegisterApp 失败: %s", lifecycleErrDesc("RegisterApp", e))
	} else {
		rv.Clear()
	}
	registered := true
	defer func() {
		if registered {
			if rv, e := oleutil.CallMethod(api, "UnRegisterApp"); e == nil {
				rv.Clear()
			}
		}
	}()

	baseGoroutines, baseHeap := sample("baseline")
	maxGoroutines := baseGoroutines

	started := false
	defer func() {
		if started {
			if rv, e := oleutil.CallMethod(api, "StopApp"); e == nil {
				rv.Clear()
			}
		}
	}()

	reachedLimit := false
	limitRound := 0
	for i := 0; i < maxRounds; i++ {
		round := i + 1

		if rv, e := oleutil.CallMethod(api, "StartApp", "", int32(4)); e != nil {
			if code, ok := lifecycleHResult(e); ok && int64(code) == errAppPoolFull {
				t.Logf("第 %d 轮 StartApp 触及 SDK 进程级 StartApp 累计上限 (-17714)：Register 一次的模式同样受限，证明上限与 Register/UnRegister 编排、与 sink 均无关。", round)
				reachedLimit, limitRound = true, round
				rv.Clear()
				break
			}
			t.Fatalf("第 %d 轮 StartApp 失败: %s", round, lifecycleErrDesc("StartApp", e))
		} else {
			rv.Clear()
			started = true
		}

		// Subscribe/Close 一并覆盖订阅层，证明上限与 sink 无关。
		c, err := sink.Subscribe(cfg)
		if err != nil {
			t.Fatalf("第 %d 轮 Subscribe 失败: %v", round, err)
		}
		if !c.Running() {
			c.Close()
			t.Fatalf("第 %d 轮 Subscribe 后 Conn 非运行态", round)
		}
		if err := c.Close(); err != nil {
			t.Fatalf("第 %d 轮 Close 失败: %v", round, err)
		}

		if rv, e := oleutil.CallMethod(api, "StopApp"); e != nil {
			t.Fatalf("第 %d 轮 StopApp 失败: %s", round, lifecycleErrDesc("StopApp", e))
		} else {
			rv.Clear()
			started = false
		}

		if round%20 == 0 {
			g, _ := sample("after " + itoa(round))
			if g > maxGoroutines {
				maxGoroutines = g
			}
		}
	}

	if rv, e := oleutil.CallMethod(api, "UnRegisterApp"); e == nil {
		rv.Clear()
	}
	registered = false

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
	if !reachedLimit {
		t.Errorf("预期探测到 SDK StartApp 累计上限（约 64），但 %d 轮内未触及——SDK 行为可能已变化，请复核", maxRounds)
	}

	t.Logf("PASS(正确模式对照): Register 一次 + %d 轮 Start/Stop 后，第 %d 轮触及 SDK 进程级 StartApp 累计上限。goroutines %d→%d (peak %d)，heap %.2f→%.2fMB 稳定无泄漏。与 T9 共同证明：上限源于 StartApp 累计次数，与 Register/UnRegister 编排、sink、GUID 均无关。",
		limitRound-1, limitRound, baseGoroutines, endGoroutines, maxGoroutines, baseHeap, endHeap)
}
