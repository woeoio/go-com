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
// 这是 COM 连接点事件的通用机制，不是某个组件的独有行为：当事件源与 sink
// 分处不同 apartment，且 sink 位于 STA 时，COM 会把回调 marshal 成窗口消息
// 投进该 STA 的隐藏队列；不泵则 Advise 成功但 Invoke 永远不会到达。
// 若事件源与 sink 在同一 STA 线程（如同线程直接触发），或 sink 在 MTA，
// 则不需要本函数。详见仓库 README「STA 消息泵：什么时候必须」。
//
// 调用约束：必须在创建/订阅 COM 对象的同一个 OS 线程上调用（配合
// runtime.LockOSThread），否则 STA 与消息队列错位。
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
