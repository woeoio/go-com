//go:build windows

package sink

import (
	"fmt"

	ole "github.com/go-ole/go-ole"
)

// Discover 查询 COM 对象暴露的事件接口与 DISPID。
//
// 走 IProvideClassInfo → ITypeInfo → SOURCE 接口枚举，返回事件接口的
// DISPID/名称表。若组件没有类型信息或没有 SOURCE 接口，返回 ErrNoEventIID，
// 调用方应显式给 Subscribe 传 Config.EventIID。
func Discover(progID string) ([]EventInfo, error) {
	hr := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if hr != nil && !coInitSFalse(hr) {
		return nil, hr
	}
	if hr == nil {
		defer ole.CoUninitialize()
	}

	disp, err := createFromProgID(progID)
	if err != nil {
		return nil, err
	}
	defer disp.Release()

	_, infos, err := discoverEvent(disp)
	if err != nil {
		return nil, err
	}
	return infos, nil
}

// DiscoverDispatch 在已创建的 IDispatch 上发现事件 DISPID 表。
// 适用于不能通过 ProgID 直接创建的对象（如 RTXSAPIRootObj.CreateAPIObj 返回的 APIObj）。
func DiscoverDispatch(disp *ole.IDispatch) ([]EventInfo, error) {
	_, infos, err := discoverEvent(disp)
	return infos, err
}

// DiscoverEventIIDFromDispatch 在已创建的 IDispatch 上发现默认事件接口 IID。
func DiscoverEventIIDFromDispatch(disp *ole.IDispatch) (string, error) {
	iid, _, err := discoverEvent(disp)
	return iid, err
}

// DiscoverEventIID 返回对象的默认事件接口 IID（用于显式传给 Config.EventIID）。
func DiscoverEventIID(progID string) (string, error) {
	hr := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if hr != nil && !coInitSFalse(hr) {
		return "", hr
	}
	if hr == nil {
		defer ole.CoUninitialize()
	}

	disp, err := createFromProgID(progID)
	if err != nil {
		return "", err
	}
	defer disp.Release()

	iid, _, err := discoverEvent(disp)
	if err != nil {
		return "", err
	}
	if iid == "" {
		return "", fmt.Errorf("%w: empty event IID", ErrNoEventIID)
	}
	return iid, nil
}
