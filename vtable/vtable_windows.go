//go:build windows

// Package vtable 提供通用 COM vtable 底座：IUnknown 三方法与 IDispatch 七方法的
// Go 实现样板。任何需要在 Go 里"实现 COM 接口"（事件 sink、COM 服务器对象）
// 的场景都以此为基础。
//
// 关键机制：syscall.NewCallback 把 Go 函数转成 C 可调用的函数指针，
// 按 stdcall 布局塞进 vtable。COM 要求 vtable 第一个成员是 QueryInterface，
// 且对象内存布局的第一个字段必须是指向 vtable 的指针。
//
// 回调签名严格对齐 go-ole v1.3.0 oleutil/connection.go 里已验证的 stdDispatch 样板，
// 保证 x86/amd64 两种 ABI 下都正确。
package vtable

import (
	"sync/atomic"
	"unsafe"

	ole "github.com/go-ole/go-ole"

	"github.com/woeoio/go-com/internal/comerr"
)

// IDispatchVtbl 是 IDispatch 接口的 vtable 内存布局。
// 顺序不可变：IUnknown 三方法 + IDispatch 四方法。
type IDispatchVtbl struct {
	QueryInterface   uintptr
	AddRef           uintptr
	Release          uintptr
	GetTypeInfoCount uintptr
	GetTypeInfo      uintptr
	GetIDsOfNames    uintptr
	Invoke           uintptr
}

// DispatchObject 是所有 IDispatch 实现的公共前缀。
// 嵌入此结构（作为第一个字段）即可获得 IDispatch 的 vtable 与引用计数。
//
// 用法：
//
//	type MySink struct {
//	    vtable.DispatchObject        // 必须是第一个字段
//	    ... 自有字段 ...
//	}
type DispatchObject struct {
	LpVtbl *IDispatchVtbl
	Ref    int32
}

// Config 是 Init 的配置。
type Config struct {
	// IID 是本对象额外支持的接口 IID（事件接口），可为 nil。
	IID *ole.GUID
	// Invoke 处理事件/方法分派，必填。
	Invoke InvokeFunc
	// GetIDs 处理名字到 DISPID 的映射，可为 nil（返回 E_NOTIMPL）。
	GetIDs GetIDsFunc
}

// Init 初始化 vtable 并绑定全部七个回调。
func (o *DispatchObject) Init(cfg Config) {
	vt := &IDispatchVtbl{
		QueryInterface:   syscallNewCallback(dispQueryInterface),
		AddRef:           syscallNewCallback(dispAddRef),
		Release:          syscallNewCallback(dispRelease),
		GetTypeInfoCount: syscallNewCallback(dispGetTypeInfoCount),
		GetTypeInfo:      syscallNewCallback(dispGetTypeInfo),
		GetIDsOfNames:    syscallNewCallback(dispGetIDsOfNames),
		Invoke:           syscallNewCallback(dispInvoke),
	}
	o.LpVtbl = vt
	atomic.StoreInt32(&o.Ref, 1)
	o.register(cfg)
}

// AsUnknown 返回可传给 go-ole Advise / ConnectObject 的 IUnknown 指针。
func (o *DispatchObject) AsUnknown() *ole.IUnknown {
	return (*ole.IUnknown)(unsafe.Pointer(&o.LpVtbl))
}

// AsDispatch 返回 IDispatch 指针。
func (o *DispatchObject) AsDispatch() *ole.IDispatch {
	return (*ole.IDispatch)(unsafe.Pointer(&o.LpVtbl))
}

func (o *DispatchObject) AddRef() int32   { return atomic.AddInt32(&o.Ref, 1) }
func (o *DispatchObject) Release() int32  { return atomic.AddInt32(&o.Ref, -1) }
func (o *DispatchObject) RefCount() int32 { return atomic.LoadInt32(&o.Ref) }

// InvokeFunc 是 IDispatch::Invoke 的业务回调。
// params 是原始 DISPPARAMS（字段未导出，用 RawDISPPARAMS 解读）。
// 返回 HRESULT（comerr.S_OK / E_*）。
type InvokeFunc func(this *DispatchObject, dispID int32, flags int16, params *RawDISPPARAMS) int32

// GetIDsFunc 是 IDispatch::GetIDsOfNames 的业务回调。
type GetIDsFunc func(this *DispatchObject, names []string) map[string]int32

// RawDISPPARAMS 与 ole.DISPPARAMS 内存布局一致但字段导出，供回调读参数。
// 布局（x86/x64 一致：两个指针 + 两个 uint32）：
//
//	rgvarg            *RawVARIANT   （逆序：rgvarg[0] 是最后一个参数）
//	rgdispidNamedArgs *int32
//	cArgs             uint32
//	cNamedArgs        uint32
type RawDISPPARAMS struct {
	Rgvarg            *RawVARIANT
	RgdispidNamedArgs *int32
	CArgs             uint32
	CNamedArgs        uint32
}

// ---- vtable 七方法的 Go 回调实现（签名对齐 go-ole stdDispatch）---------

func dispQueryInterface(this *ole.IUnknown, iid *ole.GUID, punk **ole.IUnknown) uint32 {
	obj := fromThis(this)
	*punk = nil
	if ole.IsEqualGUID(iid, ole.IID_IUnknown) || ole.IsEqualGUID(iid, ole.IID_IDispatch) {
		obj.AddRef()
		*punk = obj.AsUnknown()
		return hr32(comerr.S_OK)
	}
	if ent, ok := obj.get(); ok && ent.cfg.IID != nil && ole.IsEqualGUID(iid, ent.cfg.IID) {
		obj.AddRef()
		*punk = obj.AsUnknown()
		return hr32(comerr.S_OK)
	}
	return hr32(comerr.E_NOINTERFACE)
}

func dispAddRef(this *ole.IUnknown) int32 {
	return fromThis(this).AddRef()
}

func dispRelease(this *ole.IUnknown) int32 {
	obj := fromThis(this)
	n := obj.Release()
	if n == 0 {
		obj.remove()
	}
	return n
}

func dispGetTypeInfoCount(pcount *int) uintptr {
	if pcount != nil {
		*pcount = 0
	}
	return hrPtr(comerr.S_OK)
}

func dispGetTypeInfo(_ *uintptr) uintptr {
	return hrPtr(comerr.E_NOTIMPL)
}

// 注意：回调参数不能用 Go slice —— 386 下 syscall.NewCallback 要求每个参数
// 不超过 uintptr（slice 是 12 字节），会直接 panic。COM 原生签名就是指针+计数，
// 在回调内部用 unsafe.Slice 还原即可。
func dispGetIDsOfNames(this *ole.IUnknown, _ *ole.GUID, names **uint16, namelen uint32, _ uint32, pdisp *int32) uintptr {
	obj := fromThis(this)
	ent, ok := obj.get()
	if !ok || ent.cfg.GetIDs == nil {
		return hrPtr(comerr.E_NOTIMPL)
	}
	n := int(namelen)
	wnames := unsafe.Slice(names, n)
	ids := unsafe.Slice(pdisp, n)
	goNames := make([]string, n)
	for i, p := range wnames {
		goNames[i] = ole.LpOleStrToString(p)
	}
	m := ent.cfg.GetIDs(obj, goNames)
	for i, name := range goNames {
		id, ok := m[name]
		if !ok {
			return hrPtr(comerr.E_INVALIDARG)
		}
		ids[i] = id
	}
	return hrPtr(comerr.S_OK)
}

func dispInvoke(this *ole.IUnknown, dispid int32, _ *ole.GUID, _ uint32, flags int16, dispparams *ole.DISPPARAMS, _ *ole.VARIANT, _ *ole.EXCEPINFO, _ *uint32) uintptr {
	obj := fromThis(this)
	ent, ok := obj.get()
	if !ok || ent.cfg.Invoke == nil {
		return hrPtr(comerr.E_NOTIMPL)
	}
	hr := ent.cfg.Invoke(obj, dispid, flags, (*RawDISPPARAMS)(unsafe.Pointer(dispparams)))
	return uintptr(hr)
}

// fromThis 从 COM 传入的 IUnknown 指针还原 DispatchObject。
// COM 保证 this 指向对象起始地址，即 LpVtbl 字段地址。
func fromThis(this *ole.IUnknown) *DispatchObject {
	return (*DispatchObject)(unsafe.Pointer(this))
}

// hr32 把 int32 HRESULT 按位转成 uint32（失败码高位为 1）。
// Go 不允许常量隐式转换，这里用运行时变量中转。
func hr32(hr int32) uint32 { return uint32(hr) }

// hrPtr 同上，转成 uintptr（syscall.NewCallback 回调返回类型）。
func hrPtr(hr int32) uintptr { return uintptr(uint32(hr)) }

// SetByRefBool 把 v 当作 VT_BYREF|VT_BOOL 参数，向其指针写入 VARIANT_BOOL。
// COM 的 VARIANT_BOOL 是 2 字节：VARIANT_TRUE=-1(0xFFFF)，VARIANT_FALSE=0。
// 事件源（如 RTX SDK 的 VB6 组件）据此决定是否保留临时文件，必须在
// IDispatch::Invoke 返回前同步回写才生效。
// 用函数而非方法，避免 386/amd64 各写一份；两平台 RawVARIANT.Val 都是 int64 存指针。
// 返回 true 表示类型匹配且已回写；false 表示不是 byref bool 或指针为空。
func SetByRefBool(v *RawVARIANT, value bool) bool {
	if v == nil || v.VT != (0x4000|0x000B) || v.Val == 0 { // VT_BYREF|VT_BOOL
		return false
	}
	// 把 Val 的位模式重解释为指针：避免 int64→uintptr→Pointer 的 vet 告警，
	// 在 386（指针 4 字节，取低位）与 amd64（8 字节）下都成立。
	p := (*int16)(*(*unsafe.Pointer)(unsafe.Pointer(&v.Val)))
	if value {
		*p = -1 // VARIANT_TRUE
	} else {
		*p = 0 // VARIANT_FALSE
	}
	return true
}
