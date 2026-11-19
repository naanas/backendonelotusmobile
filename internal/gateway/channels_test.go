package gateway

import "testing"

func TestChannelFee(t *testing.T) {
	c := ChannelOption{FeeFlat: 750, FeePercent: 0.7}
	// 125.000 × 0,7% = 875 → 750 + 875
	if got := c.Fee(125000); got != 1625 {
		t.Fatalf("fee = %d, mau 1625", got)
	}
	// Pembulatan ke atas: 1.001 × 0,7% = 7,007 → 8
	if got := (ChannelOption{FeePercent: 0.7}).Fee(1001); got != 8 {
		t.Fatalf("fee = %d, mau 8", got)
	}
	if got := (ChannelOption{FeeFlat: 4000}).Fee(0); got != 4000 {
		t.Fatalf("fee = %d, mau 4000", got)
	}
}

func TestFindChannel(t *testing.T) {
	list := []ChannelOption{{Code: "qris"}, {Code: "BCAVA"}, {Code: "bni"}, {Code: "ovo"}}
	for code, want := range map[string]string{"QRIS": "qris", "bcava": "BCAVA", "BNIVA": "bni", "OVO": "ovo"} {
		got, ok := FindChannel(list, code)
		if !ok || got.Code != want {
			t.Fatalf("FindChannel(%q) = %q,%v; mau %q", code, got.Code, ok, want)
		}
	}
	if _, ok := FindChannel(list, "DANA"); ok {
		t.Fatal("DANA tidak aktif, harusnya tidak ketemu")
	}
}
