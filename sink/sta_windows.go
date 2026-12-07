//go:build windows

package sink

import (
	"syscall"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procPeekMessageW     = user32.NewProc("PeekMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
)

const (
	pmRemove = 0x0001
)

type point struct {
	X int32
	Y int32
}

type msg struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       point
	LPrivate uint32
}

// PumpSTA 处理当前 STA 线程 windows 消息队列中的一条消息。
//
// 连接点事件有些组件直接在回调线程调用 sink，有些（如 RTXSAPIObj）会通过
// STA 消息队列投递。后者必须在创建/订阅 COM 对象的线程上调用本函数，
// 否则 Invoke 永远不会到达。
//
// 返回 true 表示本轮处理了消息；调用方可在事件等待循环里配合 ticker 反复调用。
func PumpSTA() bool {
	var m msg
	r, _, _ := procPeekMessageW.Call(
		uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove)
	if r == 0 {
		return false
	}
	_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
	_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	return true
}
