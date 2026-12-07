//go:build windows

package sink

import (
	"testing"
	"unsafe"

	ole "github.com/go-ole/go-ole"

	"github.com/woeoio/go-com/vtable"
)

// TestConvertArgsOrder 验证 DISPPARAMS 逆序修正：
// COM 的 rgvarg[0] 是最后一个参数，转换后 Args[0] 应是第一个参数。
func TestConvertArgsOrder(t *testing.T) {
	// 构造两个 VT_I4 参数，值分别为 11（第一个）和 22（第二个）。
	// COM 布局：rgvarg[0]=22（最后参数），rgvarg[1]=11（第一参数）。
	v0 := ole.NewVariant(ole.VT_I4, int64(22))
	v1 := ole.NewVariant(ole.VT_I4, int64(11))
	items := []ole.VARIANT{v0, v1}
	defer items[0].Clear()
	defer items[1].Clear()

	params := &vtable.RawDISPPARAMS{
		Rgvarg: (*vtable.RawVARIANT)(unsafe.Pointer(&items[0])),
		CArgs:  2,
	}
	got := convertArgs(params)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].Value != int32(11) {
		t.Errorf("Args[0] = %v (%T), want 11 (first param)", got[0].Value, got[0].Value)
	}
	if got[1].Value != int32(22) {
		t.Errorf("Args[1] = %v (%T), want 22 (second param)", got[1].Value, got[1].Value)
	}
	if got[0].VType != uint16(ole.VT_I4) {
		t.Errorf("VType = %d, want %d", got[0].VType, ole.VT_I4)
	}
}

func TestConvertArgsNil(t *testing.T) {
	if got := convertArgs(nil); got != nil {
		t.Errorf("convertArgs(nil) = %v, want nil", got)
	}
	if got := convertArgs(&vtable.RawDISPPARAMS{}); got != nil {
		t.Errorf("convertArgs(empty) = %v, want nil", got)
	}
}
