//go:build windows

package vtable

import (
	"sync"
	"unsafe"
)

type entry struct {
	cfg Config
}

// reg 保存 DispatchObject 指针 → 配置 的映射。
// COM 回调只拿到 IUnknown 指针，需要据此找回 Go 侧的业务回调。
// 用指针值（uintptr）做 key，避免把 Go 指针长期存进 map 触发 GC 问题。
var (
	regMu sync.RWMutex
	reg   = map[uintptr]*entry{}
)

func (o *DispatchObject) key() uintptr { return uintptr(unsafe.Pointer(o)) }

func (o *DispatchObject) register(cfg Config) {
	regMu.Lock()
	reg[o.key()] = &entry{cfg: cfg}
	regMu.Unlock()
}

func (o *DispatchObject) get() (*entry, bool) {
	regMu.RLock()
	e, ok := reg[o.key()]
	regMu.RUnlock()
	return e, ok
}

func (o *DispatchObject) remove() {
	regMu.Lock()
	delete(reg, o.key())
	regMu.Unlock()
}
