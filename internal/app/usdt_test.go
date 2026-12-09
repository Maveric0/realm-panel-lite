package app

import (
	"math"
	"strings"
	"testing"
)

func TestFmtUSDT(t *testing.T) {
	for micro, want := range map[int64]string{1: "0.000001", 120000: "0.12", 12_340_000: "12.34", 12_345_600: "12.3456", 5_000_000: "5.00", 7_100_000: "7.10"} {
		if got := fmtUSDT(micro); got != want {
			t.Errorf("fmtUSDT(%d) = %q, want %q", micro, got, want)
		}
	}
}

func TestUSDTBase(t *testing.T) {
	// ¥100 at 6.67 = 14.9925… USDT → 15.00; ¥66.70 at 6.67 = exactly 10.00.
	if got := usdtBase(10000, 6.67); got != 15_000_000 {
		t.Errorf("got %d", got)
	}
	if got := usdtBase(6670, 6.67); got != 10_000_000 {
		t.Errorf("exact: got %d", got)
	}
}

func TestUSDTTransfer(t *testing.T) {
	c := usdtChainByKey("bsc")
	addr := "0x6666666666666666666666666666666666666666"
	ts := hexU64(0x66000000)
	l := evmLog{
		Address: "0x55d398326f99059ff775485246999027b3197955",
		Topics: []string{transferTopic,
			"0x0000000000000000000000007777777777777777777777777777777777777777",
			"0x0000000000000000000000006666666666666666666666666666666666666666"},
		// 12.3456 USDT with 18 decimals
		Data:      "0x000000000000000000000000000000000000000000000000ab5461ca4b100000",
		Block:     40000000,
		BlockTime: &ts,
		TxHash:    "0xABCDEF01ABCDEF01ABCDEF01ABCDEF01ABCDEF01ABCDEF01ABCDEF01ABCDEF01",
		Index:     2,
	}
	p, ok := c.transfer(l, addr)
	if !ok || p.Micro != 12_345_600 || p.From != "0x7777777777777777777777777777777777777777" || p.TxHash[:6] != "0xabcd" || p.Time.Unix() != 0x66000000 {
		t.Fatalf("%v %+v", ok, p)
	}
	other := l
	other.Topics = append([]string{}, l.Topics...)
	other.Topics[2] = "0x000000000000000000000000000000000000000000000000000000000000dead"
	if _, ok := c.transfer(other, addr); ok {
		t.Fatal("transfer to another address accepted")
	}
	fake := l
	fake.Address = "0x0000000000000000000000000000000000000001"
	if _, ok := c.transfer(fake, addr); ok {
		t.Fatal("transfer of another token accepted")
	}
	gone := l
	gone.Removed = true
	if _, ok := c.transfer(gone, addr); ok {
		t.Fatal("removed log accepted")
	}
	if _, ok := usdtChainByKey("pol").transfer(l, addr); ok {
		t.Fatal("BSC token accepted on Polygon")
	}
}

func TestMedian(t *testing.T) {
	if median([]float64{7, 6.6, 6.7}) != 6.7 || math.Abs(median([]float64{6.6, 6.8})-6.7) > 1e-9 || median(nil) != 0 {
		t.Fatal("median")
	}
}

func TestTronAddr(t *testing.T) {
	// Pairs checked with an independent base58check decoder.
	for b58, h := range map[string]string{
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t": "0xa614f803b6fd780986a42c78ec9c7f77e6ded13c", // USDT
		"TEdvoHEatmDKvTh3o9vBRB9Vdtbhn4QFhy": "0x3333333333333333333333333333333333333333",
	} {
		if got, ok := tronHex(b58); !ok || got != h {
			t.Errorf("tronHex(%s) = %q %v", b58, got, ok)
		}
		if got := tronAddr(h); got != b58 {
			t.Errorf("tronAddr(%s) = %q", h, got)
		}
	}
	for _, bad := range []string{"", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6u", "tr7nhqjekqxgtci8q8zy4pl8otszgjlj6t", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj0t",
		"0xa614f803b6fd780986a42c78ec9c7f77e6ded13c", "1R7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"} {
		if h, ok := tronHex(bad); ok {
			t.Errorf("tronHex(%q) accepted as %s", bad, h)
		}
	}
	c := usdtChainByKey("trx")
	if c == nil || !c.Tron || c.PayType != "usdt_trx" || c.showAddr(c.Token) != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" {
		t.Fatalf("trx chain %+v", c)
	}
	if got := c.txLink("0xABCD"); got != "https://tronscan.org/#/transaction/abcd" {
		t.Errorf("tron link %s", got)
	}
	if got := usdtChainByKey("bsc").txLink("abcd"); got != "https://bscscan.com/tx/0xabcd" {
		t.Errorf("bsc link %s", got)
	}
}

func TestTronTransfer(t *testing.T) {
	// A USDT transfer log in the shape TRON's JSON-RPC returns it.
	c := usdtChainByKey("trx")
	ts := hexU64(0x66100000)
	l := evmLog{
		Address: "0xa614f803b6fd780986a42c78ec9c7f77e6ded13c",
		Topics: []string{transferTopic,
			"0x0000000000000000000000004444444444444444444444444444444444444444",
			"0x0000000000000000000000005555555555555555555555555555555555555555"},
		Data:      "0x0000000000000000000000000000000000000000000000000000000077359400",
		Block:     0x5000000,
		BlockTime: &ts,
		TxHash:    "0x1f2e3d4c5b6a79881f2e3d4c5b6a79881f2e3d4c5b6a79881f2e3d4c5b6a7988",
	}
	p, ok := c.transfer(l, "0x5555555555555555555555555555555555555555")
	if !ok || p.Micro != 2_000_000_000 || p.Chain != "trx" || !strings.HasPrefix(c.showAddr(p.From), "T") {
		t.Fatalf("%v %+v", ok, p)
	}
	if _, ok := usdtChainByKey("bsc").transfer(l, "0x5555555555555555555555555555555555555555"); ok {
		t.Fatal("TRON token accepted on BSC")
	}
}

func TestClaimHash(t *testing.T) {
	const h = "0x1f2e3d4c5b6a79881f2e3d4c5b6a79881f2e3d4c5b6a79881f2e3d4c5b6a7988"
	for _, in := range []string{
		h, strings.ToUpper(h[2:]), " " + h[2:] + " ",
		"https://tronscan.org/#/transaction/" + h[2:],
		"https://tronscan.org/#/transaction/" + h[2:] + "?lang=zh",
		"https://bscscan.com/tx/" + h,
		"https://polygonscan.com/tx/" + h + "#eventlog",
	} {
		if got, ok := claimHash(in); !ok || got != h {
			t.Errorf("claimHash(%q) = %q %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "0x123", h + "00", "https://tronscan.org/#/address/TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"} {
		if got, ok := claimHash(bad); ok {
			t.Errorf("claimHash(%q) accepted as %s", bad, got)
		}
	}
}
