//go:build windows

package sink

import (
	"fmt"
	"unsafe"

	ole "github.com/go-ole/go-ole"

	"github.com/woeoio/go-com/internal/comerr"
)

// discoverEventIID 尝试从 COM 对象发现其默认事件接口 IID。
//
// 一期策略：走 IProvideClassInfo.GetClassInfo 确认对象有类型信息，
// 但 go-ole v1.3.0 未封装 ITypeInfo.GetTypeAttr/GetRefTypeOfImplType，
// 完整枚举 SOURCE 接口属于二期。因此一期在拿到类型信息后返回 ErrNoEventIID，
// 引导调用方显式传 Config.EventIID（010 文档 6.3 节允许的兜底路径）。
//
// 显式 EventIID 的典型来源：
//   - test-com-server: {A1B2C3D4-3333-3333-3333-00000000000F}
//   - RTXSAPILib: 由 S2 用 ITypeInfo 现场确认后写入上层 rtxcom
func discoverEventIID(disp *ole.IDispatch) (string, error) {
	unknown, err := disp.QueryInterface(ole.IID_IProvideClassInfo)
	if err != nil {
		return "", fmt.Errorf("%w: IProvideClassInfo unavailable: %v", ErrNoEventIID, err)
	}
	defer unknown.Release()

	classInfo := (*ole.IProvideClassInfo)(unsafe.Pointer(unknown))
	ti, err := classInfo.GetClassInfo()
	if err != nil {
		return "", fmt.Errorf("%w: GetClassInfo: %v", ErrNoEventIID, err)
	}
	ti.Release()

	return "", fmt.Errorf("%w: ITypeInfo SOURCE interface enumeration is phase-2; pass Config.EventIID explicitly", ErrNoEventIID)
}

// Discover 查询 COM 对象暴露的事件接口与 DISPID（一期为最小实现）。
//
// 一期返回空列表并说明原因：go-ole v1.3.0 的 ITypeInfo 无 GetTypeAttr 高层封装，
// 完整枚举需自行调 vtable（二期）。调用方应显式传 EventIID + Handlers。
func Discover(progID string) ([]EventInfo, error) {
	hr := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if hr != nil && comerr.CodeOf(hr) != 1 {
		return nil, hr
	}
	defer ole.CoUninitialize()

	disp, err := createFromProgID(progID)
	if err != nil {
		return nil, err
	}
	defer disp.Release()

	_, err = discoverEventIID(disp)
	if err != nil {
		return nil, err
	}
	return nil, nil
}
