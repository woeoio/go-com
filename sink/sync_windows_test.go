//go:build windows

package sink

import (
	"context"
	"testing"
	"time"
	"unsafe"

	ole "github.com/go-ole/go-ole"

	"github.com/woeoio/go-com/vtable"
)

// rawParamsFromVariants 用一组 ole.VARIANT 构造 RawDISPPARAMS（保持调用的逆序布局）。
func rawParamsFromVariants(items ...ole.VARIANT) *vtable.RawDISPPARAMS {
	if len(items) == 0 {
		return &vtable.RawDISPPARAMS{}
	}
	return &vtable.RawDISPPARAMS{
		Rgvarg: (*vtable.RawVARIANT)(unsafe.Pointer(&items[0])),
		CArgs:  uint32(len(items)),
	}
}

// TestSyncHandlerOutBool 是白盒测试：直接驱动 onInvoke 的同步分支，验证
// (1) SyncHandler 在 COM 回调线程同步执行；(2) SetOutBool 按 DISPPARAMS 逆序
// 定位到 [out] pbDownload 并回写 VARIANT_BOOL；(3) 同步事件不进入异步 channel；
// (4) 同一 Conn 上的异步 Handler 仍正常工作、互不干扰。
func TestSyncHandlerOutBool(t *testing.T) {
	const (
		dispUpload = 10
		dispOther  = 11
	)

	var downloadFlag int16 // 模拟事件源传入的 [out] pbDownload 存储
	byref := ole.NewVariant(ole.VT_BOOL|ole.VT_BYREF, int64(uintptr(unsafe.Pointer(&downloadFlag))))
	info := ole.NewVariant(ole.VT_I4, 42) // 第一个参数占位（内容不参与断言）
	// byref 不拥有内存，不能 Clear；info 由 NewVariant 拥有，需 Clear。
	defer info.Clear()

	// 逆序：rgvarg[0]=最后参数 pbDownload，rgvarg[1]=第一参数 info。
	params := rawParamsFromVariants(byref, info)

	syncCalled := make(chan struct{}, 1)
	asyncCalled := make(chan struct{}, 1)

	c := &Conn{
		events: make(chan Event, 8),
		syncHandlers: map[int32]SyncHandler{
			dispUpload: func(_ context.Context, e *SyncEvent) error {
				if len(e.Args) < 1 {
					t.Errorf("SyncEvent.Args 为空")
				}
				// pbDownload 是自然序第 1 个（第二个）参数，回写 True 保留源文件。
				if !e.SetOutBool(1, true) {
					t.Errorf("SetOutBool(1,true) 返回 false")
				}
				syncCalled <- struct{}{}
				return nil
			},
		},
		handlers: map[int32]Handler{
			dispOther: func(context.Context, Event) error {
				asyncCalled <- struct{}{}
				return nil
			},
		},
		names: map[int32]string{dispUpload: "OnFileUploaded", dispOther: "OnOther"},
		done:  make(chan struct{}),
	}
	c.wg.Add(1)
	go c.pump()
	defer close(c.done)

	hr := c.onInvoke(nil, dispUpload, 0, params)
	if hr != 0 {
		t.Errorf("onInvoke(sync) = %d, want S_OK(0)", hr)
	}
	// 同步分支：返回时回写应已完成。
	if downloadFlag != -1 {
		t.Errorf("pbDownload=%d, want VARIANT_TRUE(-1)", downloadFlag)
	}
	select {
	case <-syncCalled:
	default:
		t.Error("SyncHandler 未被同步调用")
	}
	if len(c.events) != 0 {
		t.Errorf("同步事件不应进入异步 channel，实际积压 %d", len(c.events))
	}

	// 异步 Handler 仍正常：投递另一个 DispID 的单参数事件。
	pI4, clean := mkI4Params(t, 777)
	defer clean()
	c.onInvoke(nil, dispOther, 0, pI4)
	select {
	case <-asyncCalled:
	case <-time.After(2 * time.Second):
		t.Error("异步 Handler 2s 内未收到 dispOther 事件")
	}
}

// TestSyncEventSetOutBoolBounds 验证索引越界与错误类型时 SetOutBool 返回 false 且不写。
func TestSyncEventSetOutBoolBounds(t *testing.T) {
	var flag int16 = 1234
	byref := ole.NewVariant(ole.VT_BOOL|ole.VT_BYREF, int64(uintptr(unsafe.Pointer(&flag))))
	params := rawParamsFromVariants(byref)

	e := newSyncEvent(1, "e", params)
	if e.SetOutBool(-1, true) || e.SetOutBool(1, true) {
		t.Error("越界索引应返回 false")
	}
	if flag != 1234 {
		t.Errorf("越界回写不应改动目标值，flag=%d", flag)
	}
	// 索引 0 是本例唯一合法位置（单参数）。
	if !e.SetOutBool(0, false) {
		t.Error("SetOutBool(0,false) 应成功")
	}
	if flag != 0 {
		t.Errorf("回写 VARIANT_FALSE 后 flag=%d, want 0", flag)
	}
}
