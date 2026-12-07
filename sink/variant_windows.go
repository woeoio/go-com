//go:build windows

package sink

import (
	"unsafe"

	ole "github.com/go-ole/go-ole"

	"github.com/woeoio/go-com/vtable"
)

// convertArgs 把 RawDISPPARAMS 转成自然序的 []VariantValue。
//
// COM 约定：DISPPARAMS.rgvarg 里的参数是**逆序**的——
// rgvarg[0] 是最后一个参数，rgvarg[cArgs-1] 是第一个参数。
// 转换层必须翻正，否则事件参数全错位（010 文档六大技术点之一）。
func convertArgs(params *vtable.RawDISPPARAMS) []VariantValue {
	if params == nil || params.Rgvarg == nil || params.CArgs == 0 {
		return nil
	}
	n := int(params.CArgs)
	out := make([]VariantValue, n)
	// 自然序第 i 个参数 = rgvarg[n-1-i]
	for i := 0; i < n; i++ {
		items := unsafe.Slice(params.Rgvarg, n)
		raw := (*ole.VARIANT)(unsafe.Pointer(&items[n-1-i]))
		v := VariantValue{
			VType: uint16(raw.VT),
			Value: raw.Value(),
		}
		// COM 事件参数里的接口指针只在回调期间有效。sink 把事件交给异步
		// handler 前必须先 AddRef，否则 RTXSAPIObj::OnRecvMessage(IRTXSAPIMessage*)
		// 这类参数在回调返回后即失效。消费方用完需 Release。
		switch obj := v.Value.(type) {
		case *ole.IDispatch:
			if obj != nil {
				obj.AddRef()
			}
		case *ole.IUnknown:
			if obj != nil {
				obj.AddRef()
			}
		}
		out[i] = v
	}
	return out
}
