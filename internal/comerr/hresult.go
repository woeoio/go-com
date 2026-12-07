//go:build windows

// Package comerr 提供 COM HRESULT 常量与错误包装。
// 自包含定义，不依赖 go-ole 的具体常量，隔离版本变化。
package comerr

import (
	"errors"
	"fmt"
)

// HRESULT 值（32 位有符号，Windows 约定）。
// 失败码写成等价负十进制（二进制补码），避免无类型常量溢出 int32。
const (
	S_OK                   int32 = 0
	S_FALSE                int32 = 1
	E_NOINTERFACE          int32 = -2147467262 // 0x80004002
	E_NOTIMPL              int32 = -2147467263 // 0x80004001
	E_POINTER              int32 = -2147467261 // 0x80004003
	E_INVALIDARG           int32 = -2147024809 // 0x80070057
	E_FAIL                 int32 = -2147467259 // 0x80004005
	CONNECT_E_NOCONNECTION int32 = -2147221504 // 0x80040200
)

// Error 把 COM 方法返回的 int32 HRESULT 包装成 Go error。
// 约定：>= 0 成功，< 0 失败。
type Error struct {
	Code int32
	Op   string
}

func (e *Error) Error() string {
	if e.Op != "" {
		return fmt.Sprintf("%s: HRESULT 0x%08X", e.Op, uint32(e.Code))
	}
	return fmt.Sprintf("HRESULT 0x%08X", uint32(e.Code))
}

// Failed 判断 HRESULT 是否为失败码。
func Failed(hr int32) bool { return hr < 0 }

// Succeeded 判断 HRESULT 是否为成功码。
func Succeeded(hr int32) bool { return hr >= 0 }

// Check 把 HRESULT 转成 error，成功返回 nil。
func Check(op string, hr int32) error {
	if Failed(hr) {
		return &Error{Code: hr, Op: op}
	}
	return nil
}

// CodeOf 从 error 中提取 HRESULT，非 comerr.Error 返回 E_FAIL。
func CodeOf(err error) int32 {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return E_FAIL
}
