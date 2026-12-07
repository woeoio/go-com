//go:build windows && 386

package vtable

// RawVARIANT 在 386 下的内存布局，与 ole.VARIANT(variant_386.go) 一致：
//
//	VT         VT     // offset 0, 2 bytes
//	wReserved1 uint16 // offset 2
//	wReserved2 uint16 // offset 4
//	wReserved3 uint16 // offset 6
//	Val        int64  // offset 8, 8 bytes（共 16 字节，8 对齐在 386 下按 4 对齐）
type RawVARIANT struct {
	VT         uint16
	WReserved1 uint16
	WReserved2 uint16
	WReserved3 uint16
	Val        int64
}

// Int64Val 返回 Val 字段的原始 64 位值。
func (v *RawVARIANT) Int64Val() int64 { return v.Val }
