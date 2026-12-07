//go:build windows

package vtable

import "syscall"

// syscallNewCallback 把 Go 函数转成 C 可调用的函数指针。
// 抽成函数是为了在测试里可替换，也便于将来适配不同 Go 版本。
func syscallNewCallback(fn interface{}) uintptr {
	return syscall.NewCallback(fn)
}
