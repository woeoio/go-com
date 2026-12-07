//go:build windows

package sink

import (
	"unsafe"

	ole "github.com/go-ole/go-ole"
)

// advise 建立连接点订阅，返回 point 与 cookie。
// 不用 oleutil.ConnectObject，因为它不暴露 point，Close 时无法 Unadvise；
// 手动走 FindConnectionPoint + Advise 才能正确释放。
func advise(disp *ole.IDispatch, iid *ole.GUID, sinkUnknown *ole.IUnknown) (*ole.IConnectionPoint, uint32, error) {
	unknown, err := disp.QueryInterface(ole.IID_IConnectionPointContainer)
	if err != nil {
		return nil, 0, err
	}
	container := (*ole.IConnectionPointContainer)(unsafe.Pointer(unknown))
	defer container.Release()

	var point *ole.IConnectionPoint
	if err := container.FindConnectionPoint(iid, &point); err != nil {
		return nil, 0, err
	}
	cookie, err := point.Advise(sinkUnknown)
	if err != nil {
		point.Release()
		return nil, 0, err
	}
	return point, cookie, nil
}

// unadvise 退订并释放连接点。
func unadvise(point *ole.IConnectionPoint, cookie uint32) error {
	if point == nil {
		return nil
	}
	err := point.Unadvise(cookie)
	point.Release()
	return err
}
