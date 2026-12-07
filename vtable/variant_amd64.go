//go:build windows && amd64

package vtable

// RawVARIANT 在 amd64 下的内存布局，与 ole.VARIANT(variant_amd64.go) 一致：
//
//	VT         uint16    // offset 0
//	wReserved1 uint16    // offset 2
//	wReserved2 uint16    // offset 4
//	wReserved3 uint16    // offset 6
//	Val        int64     // offset 8
//	_          [8]byte   // offset 16（共 24 字节）
type RawVARIANT struct {
	VT         uint16
	WReserved1 uint16
	WReserved2 uint16
	WReserved3 uint16
	Val        int64
	_          [8]byte
}

// Int64Val 返回 Val 字段的原始 64 位值。
func (v *RawVARIANT) Int64Val() int64 { return v.Val }
