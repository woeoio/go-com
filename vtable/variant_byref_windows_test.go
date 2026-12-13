//go:build windows

package vtable

import (
	"testing"
	"unsafe"
)

// ptrVal 把指针位模式放进 int64（386/amd64 通用），避开 vet 告警。
func ptrVal(p unsafe.Pointer) int64 {
	return *(*int64)(unsafe.Pointer(&p))
}

// TestSetByRefBool 验证 VT_BYREF|VT_BOOL 回写按 COM 标准写 2 字节 VARIANT_BOOL：
// VARIANT_TRUE=-1 / VARIANT_FALSE=0；非 byref bool 类型不写。
func TestSetByRefBool(t *testing.T) {
	var b int16 = 0
	// RawVARIANT.Val 存指针（386/amd64 均按 int64 放指针值）。
	v := &RawVARIANT{VT: 0x400B /* VT_BYREF|VT_BOOL */, Val: ptrVal(unsafe.Pointer(&b))}

	if !SetByRefBool(v, true) {
		t.Fatal("SetByRefBool(true) 返回 false，want true")
	}
	if b != -1 {
		t.Errorf("回写后 b=%d, want VARIANT_TRUE(-1)", b)
	}
	if !SetByRefBool(v, false) {
		t.Fatal("SetByRefBool(false) 返回 false，want true")
	}
	if b != 0 {
		t.Errorf("回写后 b=%d, want VARIANT_FALSE(0)", b)
	}
}

// TestSetByRefBoolRejectsWrongType 验证非 byref bool / 空指针不回写。
func TestSetByRefBoolRejectsWrongType(t *testing.T) {
	var b int16 = 1234
	cases := []struct {
		name string
		v    *RawVARIANT
	}{
		{"nil", nil},
		{"byval bool", &RawVARIANT{VT: 0x000B, Val: ptrVal(unsafe.Pointer(&b))}},
		{"byref i4", &RawVARIANT{VT: 0x4003, Val: ptrVal(unsafe.Pointer(&b))}},
		{"nil pointer", &RawVARIANT{VT: 0x400B, Val: 0}},
	}
	for _, tc := range cases {
		if SetByRefBool(tc.v, true) {
			t.Errorf("%s: SetByRefBool 返回 true, want false", tc.name)
		}
	}
	if b != 1234 {
		t.Errorf("错误类型的用例不应改动目标值，b=%d, want 1234", b)
	}
}
