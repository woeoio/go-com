//go:build windows

package sink

import (
	"context"
	"runtime"
	"testing"
	"time"
	"unsafe"

	ole "github.com/go-ole/go-ole"

	"github.com/woeoio/go-com/vtable"
)

// mkI4Params 构造只有一个 VT_I4 参数的 RawDISPPARAMS，返回清理函数。
// 单参数场景避开 COM 的 rgvarg 逆序歧义，专注验证"按 DispID 路由"本身。
func mkI4Params(t *testing.T, value int64) (*vtable.RawDISPPARAMS, func()) {
	t.Helper()
	item := ole.NewVariant(ole.VT_I4, value)
	params := &vtable.RawDISPPARAMS{
		Rgvarg: (*vtable.RawVARIANT)(unsafe.Pointer(&item)),
		CArgs:  1,
	}
	return params, func() { item.Clear() }
}

// TestMultiDispIDRouting 对应 010 文档 T6：同时订阅两个 DispID
// （OnRecvMessage=1 / OnAppStop=2），各自进对应 Handler，无串线；
// 未订阅的 DispID 应被 onInvoke 忽略，不进任何 Handler。
//
// 这是白盒单测：直接驱动 onInvoke → events → pump → handler 全链路，
// 不依赖真实 COM 组件或 RTX Server，CI（windows-latest）go test ./... 即可覆盖。
// vtable 层把 dispid 正确传入 onInvoke 的能力已由 examples/testcomserver 的 S3 覆盖。
func TestMultiDispIDRouting(t *testing.T) {
	const (
		dispRecv    int32 = 1
		dispStop    int32 = 2
		dispUnknown int32 = 99
	)

	recvCh := make(chan Event, 4)
	stopCh := make(chan Event, 4)

	c := &Conn{
		events: make(chan Event, 8),
		handlers: map[int32]Handler{
			dispRecv: func(_ context.Context, e Event) error {
				recvCh <- e
				return nil
			},
			dispStop: func(_ context.Context, e Event) error {
				stopCh <- e
				return nil
			},
		},
		names: map[int32]string{
			dispRecv: "OnRecvMessage",
			dispStop: "OnAppStop",
		},
		done: make(chan struct{}),
	}
	c.wg.Add(1) // pump() 退出时会 wg.Done()，手动构造 Conn 必须配对。
	go c.pump()
	defer close(c.done)

	// 分别投递两个已订阅事件，各带一个可区分的参数值。
	pRecv, cleanRecv := mkI4Params(t, 111)
	defer cleanRecv()
	c.onInvoke(nil, dispRecv, 0, pRecv)

	pStop, cleanStop := mkI4Params(t, 222)
	defer cleanStop()
	c.onInvoke(nil, dispStop, 0, pStop)

	// 未订阅的 DispID：onInvoke 应直接忽略，不进 channel、不进任何 Handler。
	pUnknown, cleanUnknown := mkI4Params(t, 333)
	defer cleanUnknown()
	hr := c.onInvoke(nil, dispUnknown, 0, pUnknown)
	if hr != 0 { // comerr.S_OK == 0
		t.Errorf("未订阅 DispID 的 onInvoke 返回 %d, want S_OK(0)", hr)
	}

	// 断言 1：OnRecvMessage 进 recv handler，DispID/Name/参数都正确。
	select {
	case e := <-recvCh:
		if e.DispID != dispRecv {
			t.Errorf("recv handler 收到 DispID=%d, want %d", e.DispID, dispRecv)
		}
		if e.Name != "OnRecvMessage" {
			t.Errorf("recv handler 收到 Name=%q, want OnRecvMessage", e.Name)
		}
		if len(e.Args) != 1 || e.Args[0].Value != int32(111) {
			t.Errorf("recv handler 参数 = %+v, want [111]", e.Args)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("recv handler 2s 内未收到 OnRecvMessage")
	}

	// 断言 2：OnAppStop 进 stop handler，且没有串到 recv handler。
	select {
	case e := <-stopCh:
		if e.DispID != dispStop {
			t.Errorf("stop handler 收到 DispID=%d, want %d", e.DispID, dispStop)
		}
		if e.Name != "OnAppStop" {
			t.Errorf("stop handler 收到 Name=%q, want OnAppStop", e.Name)
		}
		if len(e.Args) != 1 || e.Args[0].Value != int32(222) {
			t.Errorf("stop handler 参数 = %+v, want [222]", e.Args)
		}
	case e := <-recvCh:
		t.Fatalf("串线：OnAppStop 进了 recv handler（DispID=%d 参数=%+v）", e.DispID, e.Args)
	case <-time.After(2 * time.Second):
		t.Fatal("stop handler 2s 内未收到 OnAppStop")
	}

	// 断言 3：两个 Handler 都不应再有多余事件（确认未订阅 DispID 被忽略、无重复投递）。
	runtime.Gosched()
	time.Sleep(20 * time.Millisecond)
	select {
	case e := <-recvCh:
		t.Fatalf("recv handler 收到多余事件 DispID=%d（未订阅事件可能未忽略）", e.DispID)
	default:
	}
	select {
	case e := <-stopCh:
		t.Fatalf("stop handler 收到多余事件 DispID=%d（未订阅事件可能未忽略）", e.DispID)
	default:
	}

	t.Log("T6 PASS: 双 DispID 各进各的 Handler、无串线，未订阅 DispID 被忽略")
}
