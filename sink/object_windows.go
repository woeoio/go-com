//go:build windows

package sink

import (
	"fmt"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"
)

// createFromProgID 用 ProgID 创建对象并返回 IDispatch。
// oleutil.CreateObject 返回 *IUnknown，需 QueryInterface 转 IDispatch。
func createFromProgID(progID string) (*ole.IDispatch, error) {
	unknown, err := oleutil.CreateObject(progID)
	if err != nil {
		return nil, err
	}
	defer unknown.Release()
	disp, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, fmt.Errorf("sink: QueryInterface IDispatch: %w", err)
	}
	return disp, nil
}

// createFromCLSID 用 CLSID 字符串创建对象并返回 IDispatch。
func createFromCLSID(clsidStr string) (*ole.IDispatch, error) {
	clsid, err := ole.CLSIDFromString(clsidStr)
	if err != nil {
		return nil, fmt.Errorf("sink: bad CLSID %q: %w", clsidStr, err)
	}
	unknown, err := ole.CreateInstance(clsid, ole.IID_IUnknown)
	if err != nil {
		return nil, err
	}
	defer unknown.Release()
	disp, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, fmt.Errorf("sink: QueryInterface IDispatch: %w", err)
	}
	return disp, nil
}
