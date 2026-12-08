//go:build windows && integration

package rtx

import (
	"context"
	"runtime"
	"strings"
	"testing"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

// TestT7SubscribeStress 对应 010 文档 T7（S5 长稳）：
// 在同一 RTXSAPIObj 上循环 Subscribe → Close 100 次，验证引用计数无泄漏、
// goroutine 回落、内存曲线平稳、全程无崩溃。
//
// 说明：
//   - 不依赖 RTX Server 在线：T4 已证明 Advise/Unadvise 是本地 COM 连接点操作，
//     因此这里不做 RegisterApp/StartApp，也不触发真实 OnRecvMessage（那需要服务端推消息）。
//     本用例聚焦"连接点生命周期"本身——这也正是历史上 ownsDisp bug 的暴露面：
//     若 Close 误释放借出的 cfg.Dispatch，第 2 次 Subscribe 就会 E_NOINTERFACE。
//   - 顺带在每轮同时订阅 OnRecvMessage(1) 与 OnAppStop(2)，覆盖多 DispID 订阅表。
func TestT7SubscribeStress(t *testing.T) {
	const iterations = 100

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

	iid, err := sink.DiscoverEventIIDFromDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverEventIIDFromDispatch: %v", err)
	}
	infos, err := sink.DiscoverDispatch(api)
	if err != nil {
		t.Fatalf("DiscoverDispatch: %v", err)
	}

	// 订阅表：OnRecvMessage + OnAppStop（若组件提供），各写独立 channel 便于核验无串线。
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
		t.Fatalf("T7: 未发现可订阅事件: %+v", infos)
	}
	cfg := sink.Config{Dispatch: api, EventIID: iid, Handlers: handlers, Channel: 16}

	sample := func(label string) (goroutines int, heapMB float64) {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		goroutines = runtime.NumGoroutine()
		heapMB = float64(ms.HeapAlloc) / (1 << 20)
		t.Logf("T7 sample %s: goroutines=%d heapAlloc=%.2fMB", label, goroutines, heapMB)
		return
	}

	baseGoroutines, baseHeap := sample("baseline")
	var maxGoroutines = baseGoroutines

	for i := 0; i < iterations; i++ {
		conn, err := sink.Subscribe(cfg)
		if err != nil {
			t.Fatalf("T7 第 %d 次 Subscribe 失败: %v（若报 E_NOINTERFACE，检查 ownsDisp 回归）", i+1, err)
		}
		if !conn.Running() {
			t.Fatalf("T7 第 %d 次 Subscribe 后 Conn 非运行态", i+1)
		}
		if err := conn.Close(); err != nil {
			t.Fatalf("T7 第 %d 次 Close 失败: %v", i+1, err)
		}
		if (i+1)%25 == 0 {
			g, _ := sample("after " + itoa(i+1))
			if g > maxGoroutines {
				maxGoroutines = g
			}
		}
	}

	endGoroutines, endHeap := sample("final")

	// 判据 1：goroutine 数量回落到基线附近（pump goroutine 每轮都该退出）。
	// 允许 +2 的调度余量；持续增长说明 pump 泄漏或 Close 未 Wait。
	if endGoroutines > baseGoroutines+2 {
		t.Errorf("T7 goroutine 泄漏：baseline=%d final=%d（阈值 +2）", baseGoroutines, endGoroutines)
	}
	// 判据 2：内存无持续增长。100 次订阅的合理增量很小；放宽到 8MB 容忍 GC 抖动，
	// 真正的泄漏（每轮泄漏一个 sink 对象）会远超此值。
	if growth := endHeap - baseHeap; growth > 8 {
		t.Errorf("T7 内存增长过大：baseline=%.2fMB final=%.2fMB growth=%.2fMB（阈值 8MB）", baseHeap, endHeap, growth)
	}
	// 判据 3：过程中 goroutine 峰值也不能偏离基线太多。
	if maxGoroutines > baseGoroutines+4 {
		t.Errorf("T7 goroutine 峰值过高：baseline=%d peak=%d", baseGoroutines, maxGoroutines)
	}

	t.Logf("T7 PASS: %d 次 Subscribe/Close 完成，goroutines %d→%d (peak %d)，heap %.2f→%.2fMB，订阅事件数=%d",
		iterations, baseGoroutines, endGoroutines, maxGoroutines, baseHeap, endHeap, len(handlers))
}

// itoa 避免为测试引入 strconv（保持依赖最小）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
