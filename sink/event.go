//go:build windows

// Package sink 提供通用 dispinterface COM 事件订阅，不含任何业务概念。
// DISPID → Handler 的映射由调用方传入；事件参数以自有类型暴露，隔离 go-ole。
package sink

import (
	"context"

	"github.com/woeoio/go-com/vtable"
)

// VariantValue 是自有类型，隔离 go-ole 的 VARIANT。
// VType 是 VT_* 常量值（用本包定义的数字，不暴露 ole.VARTYPE）。
type VariantValue struct {
	VType uint16
	Value any
}

// Event 是一次 COM 事件分派。
type Event struct {
	DispID int32  // 事件 DISPID
	Name   string // 从 ITypeInfo 解析的名字，失败为空
	// Args 已按自然序排列（DISPPARAMS 逆序已修正）。
	// 其中 IDispatch/IUnknown 参数已由 sink AddRef，消费方用完后必须 Release。
	Args []VariantValue
}

// Handler 处理一次事件。返回 error 只用于记录/上报，不影响 COM 回调线程。
// Handler 在独立 pump goroutine 上异步执行，不能回写 [out] 参数。
type Handler func(ctx context.Context, e Event) error

// SyncEvent 是同步事件，在 COM 回调（STA）线程内直接处理。
// 与 Event 相比多出 [out] 参数回写能力；raw 指向原始 DISPPARAMS，仅在本次
// handler 调用期间有效，禁止缓存。
type SyncEvent struct {
	DispID int32
	Name   string
	Args   []VariantValue
	raw    *vtable.RawDISPPARAMS
}

// SyncHandler 在 COM 回调线程同步执行，可回写 [out] 参数。
// 纪律：必须快速返回，绝不能做网络/文件 I/O 等慢操作或再发起 COM 调用。
// 返回 error 只用于记录/上报，不影响 HRESULT。
type SyncHandler func(ctx context.Context, e *SyncEvent) error

// EventInfo 描述一个可订阅事件。
type EventInfo struct {
	DispID int32
	Name   string
}

// Config 是 Subscribe 的参数。
type Config struct {
	// ProgID 或 CLSID 二选一（ProgID 优先）。
	ProgID string
	CLSID  string
	// EventIID 事件接口 IID；留空则用 ITypeInfo 自动发现（发现失败会报错）。
	EventIID string
	// Handlers DISPID → 异步处理函数（在 pump goroutine 执行，不能回写 [out] 参数）。
	Handlers map[int32]Handler
	// SyncHandlers DISPID → 同步处理函数（在 COM 回调线程执行，可回写 [out] 参数）。
	// 与 Handlers 可共存；同一 DISPID 同时存在时，同步处理器优先且不再走异步。
	// 同步处理器必须快速返回，不能做慢操作。
	SyncHandlers map[int32]SyncHandler
	// Channel 内部事件 channel 容量，默认 1024。
	Channel int
	// Dispatch 直接传入已创建的 IDispatch（高级用法，与 ProgID/CLSID 互斥）。
	Dispatch any
}
