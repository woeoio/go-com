package comerr

import (
	"errors"
	"testing"
)

func TestHRESULTClassification(t *testing.T) {
	cases := []struct {
		hr       int32
		failed   bool
		succeeded bool
	}{
		{S_OK, false, true},
		{S_FALSE, false, true},
		{E_NOTIMPL, true, false},
		{E_NOINTERFACE, true, false},
		{E_INVALIDARG, true, false},
	}
	for _, c := range cases {
		if Failed(c.hr) != c.failed {
			t.Errorf("Failed(0x%08X) = %v, want %v", uint32(uint32(c.hr)), Failed(c.hr), c.failed)
		}
		if Succeeded(c.hr) != c.succeeded {
			t.Errorf("Succeeded(0x%08X) = %v, want %v", uint32(uint32(c.hr)), Succeeded(c.hr), c.succeeded)
		}
	}
}

func TestCheckAndCodeOf(t *testing.T) {
	if err := Check("op", S_OK); err != nil {
		t.Fatalf("Check(S_OK) = %v, want nil", err)
	}
	err := Check("test", E_NOINTERFACE)
	if err == nil {
		t.Fatal("Check(E_NOINTERFACE) = nil, want error")
	}
	var ce *Error
	if !errors.As(err, &ce) {
		t.Fatalf("Check error type = %T, want *comerr.Error", err)
	}
	if ce.Code != E_NOINTERFACE {
		t.Errorf("Code = %d, want %d", ce.Code, E_NOINTERFACE)
	}
	if got := CodeOf(err); got != E_NOINTERFACE {
		t.Errorf("CodeOf = %d, want %d", got, E_NOINTERFACE)
	}
	if got := CodeOf(errors.New("plain")); got != E_FAIL {
		t.Errorf("CodeOf(plain) = %d, want E_FAIL", got)
	}
}
