//go:build windows && integration

package testcomserver

import (
	"context"
	"runtime"
	"testing"
	"time"

	ole "github.com/go-ole/go-ole"

	"github.com/woeoio/go-com/sink"
)

// TestS3OnEvent 用 test-com-server 的 FireEvent() 验证 sink 完整链路：
// 显式 EventIID → Advise → IDispatch 回调 → DISPPARAMS 逆序修正 → Handler。
//
// 必须 LockOSThread：COM 对象创建在 STA 线程上，FireEvent 的同步回调也发生在
// 同一线程；若 goroutine 被调度到其他 OS 线程，连接点回调将不可达。
func TestS3OnEvent(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	disp, ownsCOM, err := createTestObjectWithCOM()
	if err != nil {
		t.Skipf("test-com-server 未就绪（环境阻塞，见 README.md）: %v", err)
	}
	// Subscribe 接管 disp 的引用：失败路径由 Subscribe 释放，成功路径由 Conn.Close 释放。
	// 这里只负责配对本测试自己拥有的 COM 初始化。
	if ownsCOM {
		defer ole.CoUninitialize()
	}

	events := make(chan sink.Event, 4)
	conn, err := sink.Subscribe(sink.Config{
		Dispatch: disp,
		EventIID: TestEventIID,
		Handlers: map[int32]sink.Handler{
			TestOnEventDispID: func(_ context.Context, e sink.Event) error {
				select {
				case events <- e:
				default:
				}
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("sink.Subscribe: %v", err)
	}
	defer conn.Close()

	if err := fireEvent(disp); err != nil {
		t.Fatalf("FireEvent: %v", err)
	}

	select {
	case e := <-events:
		if e.DispID != TestOnEventDispID {
			t.Fatalf("DispID = %d, want %d", e.DispID, TestOnEventDispID)
		}
		if len(e.Args) != 1 {
			t.Fatalf("len(Args) = %d, want 1", len(e.Args))
		}
		var got int64
		switch n := e.Args[0].Value.(type) {
		case int32:
			got = int64(n)
		case int64:
			got = n
		case int:
			got = int64(n)
		default:
			t.Fatalf("OnEvent 参数类型 = %T, want integer", e.Args[0].Value)
		}
		if got != 999 {
			t.Fatalf("OnEvent(%d), want 999", got)
		}
		t.Logf("S3 PASS: OnEvent(999) via sink, VType=%d", e.Args[0].VType)
	case <-time.After(3 * time.Second):
		t.Fatal("3s 内未收到 OnEvent 回调")
	}
}
