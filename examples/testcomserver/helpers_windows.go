//go:build windows

// Package testcomserver 提供 go-com sink 的干净环境集成测试，
// 使用 go-ole 官方 test-com-server（dotnet 8 comhost 版，见 register.py）。
package testcomserver

import (
	"fmt"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"
)

// TestEventIID 是 ICOMTestConnectionPointEvents 的 IID：
// {A1B2C3D4-3333-3333-3333-00000000000F}，OnEvent DispId=1。
const TestEventIID = "{A1B2C3D4-3333-3333-3333-00000000000F}"

// TestOnEventDispID 是 OnEvent(int value) 的 DISPID。
const TestOnEventDispID int32 = 1

// initCOM 初始化 STA；返回 true 表示本函数拥有初始化，调用方需 CoUninitialize。
func initCOM() (bool, error) {
	err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if err != nil {
		// S_FALSE(1) = 本线程已初始化，不是错误
		if e, ok := err.(*ole.OleError); ok && e.Code() == 1 {
			return false, nil
		}
		if err.Error() == "S_FALSE" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// createTestObject 创建 ConnectionPoint 对象并返回 IDispatch。
func createTestObject() (*ole.IDispatch, error) {
	owns, err := initCOM()
	if err != nil {
		return nil, fmt.Errorf("CoInitializeEx: %w", err)
	}
	_ = owns // 进程级 COM 初始化由测试 main 管理，这里不 CoUninitialize
	unk, err := oleutil.CreateObject("TestCOM.Interface.ConnectionPoint")
	if err != nil {
		return nil, fmt.Errorf("CreateObject: %w", err)
	}
	defer unk.Release()
	disp, err := unk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, fmt.Errorf("QueryInterface IDispatch: %w", err)
	}
	return disp, nil
}

// createTestObjectWithCOM 与 createTestObject 相同，但返回 COM 初始化所有权，
// 供需要严格配对 CoUninitialize 的事件测试使用。
func createTestObjectWithCOM() (*ole.IDispatch, bool, error) {
	owns, err := initCOM()
	if err != nil {
		return nil, false, fmt.Errorf("CoInitializeEx: %w", err)
	}
	unk, err := oleutil.CreateObject("TestCOM.Interface.ConnectionPoint")
	if err != nil {
		if owns {
			ole.CoUninitialize()
		}
		return nil, false, fmt.Errorf("CreateObject: %w", err)
	}
	defer unk.Release()
	disp, err := unk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		if owns {
			ole.CoUninitialize()
		}
		return nil, false, fmt.Errorf("QueryInterface IDispatch: %w", err)
	}
	return disp, owns, nil
}

// callQueryValue 调用 QueryValue()，期望返回 999。
func callQueryValue(disp *ole.IDispatch) (int64, error) {
	v, err := oleutil.CallMethod(disp, "QueryValue")
	if err != nil {
		return 0, err
	}
	defer v.Clear()
	// go-ole 在 386 下把 VT_I4 解成 int32，x64 下常见 int64；统一收敛成 int64。
	switch n := v.Value().(type) {
	case int32:
		return int64(n), nil
	case int64:
		return n, nil
	case int:
		return int64(n), nil
	case uint32:
		return int64(n), nil
	case uint64:
		return int64(n), nil
	default:
		return 0, fmt.Errorf("QueryValue 返回意外类型 %T", n)
	}
}

// fireEvent 调用 FireEvent()，触发 OnEvent(999)。
func fireEvent(disp *ole.IDispatch) error {
	_, err := oleutil.CallMethod(disp, "FireEvent")
	return err
}

// createRTXObject 创建 RTX 服务端 SDK 根对象（32 位，仅 GOARCH=386 可用）。
func createRTXObject() (*ole.IDispatch, error) {
	_, err := initCOM()
	if err != nil {
		return nil, err
	}
	unk, err := oleutil.CreateObject("RTXSAPIRootObj.RTXSAPIRootObj")
	if err != nil {
		return nil, err
	}
	defer unk.Release()
	return unk.QueryInterface(ole.IID_IDispatch)
}
