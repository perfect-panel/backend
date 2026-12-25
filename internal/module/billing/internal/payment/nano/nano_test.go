package nano

import (
	"bytes"
	"encoding/hex"
	"math/big"
	"strings"
	"testing"
)

const (
	burnAccount    = "nano_1111111111111111111111111111111111111111111111111111hifc8npp"
	genesisAccount = "nano_3t6k35gi95xu6tergt6p69ck76ogmitsa8mnijtpxm9fkcm736xtoncuohr3"
	genesisKey     = "e89208dd038fbb269987689621d52292ae9c35941a7484756ecced92a65093ba"
	vectorPrice    = "50000000000000000000000000000"
)

func account(t *testing.T, fill byte) string {
	t.Helper()
	a, err := EncodeAccount(bytes.Repeat([]byte{fill}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAccountEncodeDecode(t *testing.T) {
	got, err := EncodeAccount(make([]byte, 32))
	if err != nil || got != burnAccount {
		t.Fatalf("EncodeAccount(zero) = %q, %v", got, err)
	}
	pub := bytes.Repeat([]byte{0xab}, 32)
	acct, _ := EncodeAccount(pub)
	back, err := DecodeAccount(acct)
	if err != nil || !bytes.Equal(back, pub) {
		t.Fatalf("round trip failed: %v", err)
	}
	if key, err := DecodeAccount(genesisAccount); err != nil || hex.EncodeToString(key) != genesisKey {
		t.Fatalf("DecodeAccount(genesis) = %x, %v", key, err)
	}
	if !SameAccount("xrb_"+acct[5:], acct) {
		t.Fatal("legacy prefix is not the same account")
	}
}

func TestAccountRejectsBadChecksumAndShape(t *testing.T) {
	bad := []string{
		burnAccount[:len(burnAccount)-1] + "q",    // checksum changed
		"nano_3" + burnAccount[6:],                // key changed, checksum kept
		"nano_" + strings.Repeat("1", 59),         // too short
		"btc_" + burnAccount[5:],                  // wrong prefix
		strings.Replace(burnAccount, "1", "0", 3), // 0 is not in the alphabet
		"nano_4" + burnAccount[6:],                // pad bits set
	}
	for _, a := range bad {
		if ValidateAccount(a) == nil {
			t.Errorf("ValidateAccount(%q) accepted", a)
		}
	}
}

func TestRawFromXNO(t *testing.T) {
	good := map[string]string{
		"1":                                "1000000000000000000000000000000",
		"0.05":                             vectorPrice,
		"0.001":                            "1000000000000000000000000000",
		".5":                               "500000000000000000000000000000",
		"0.000000000000000000000000000001": "1",
	}
	for in, want := range good {
		got, err := RawFromXNO(in)
		if err != nil || got.String() != want {
			t.Errorf("RawFromXNO(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "0.0", "-1", "1e3", "1.", "abc", "1,5", "0.0000000000000000000000000000001"} {
		if _, err := RawFromXNO(in); err == nil {
			t.Errorf("RawFromXNO(%q) accepted", in)
		}
	}
}

// The raw price is derived from the order's minor units and the operator's
// rate, and converts back exactly; nothing restates 10^30.
func TestRateConvertsMinorUnitsExactly(t *testing.T) {
	rate, err := ParseRate("2.5") // 2.5 XNO per currency unit
	if err != nil {
		t.Fatal(err)
	}
	one, _ := RawFromXNO("1")
	if want := new(big.Int).Mul(one, big.NewInt(5)); new(big.Int).Mul(rate.RawPerUnit(), big.NewInt(2)).Cmp(want) != 0 {
		t.Fatalf("rate = %s raw per unit", rate.RawPerUnit())
	}
	raw, err := rate.Raw(1990) // 19.90 units
	if err != nil {
		t.Fatal(err)
	}
	want, _ := RawFromXNO("49.75")
	if raw.Cmp(want) != 0 {
		t.Fatalf("Raw(1990) = %s, want %s", raw, want)
	}
	minor, err := rate.Minor(raw)
	if err != nil || minor != 1990 {
		t.Fatalf("Minor(Raw(1990)) = %d, %v", minor, err)
	}
	if _, err := rate.Minor(new(big.Int).Add(raw, big.NewInt(1))); err == nil {
		t.Fatal("a raw amount between two minor units was accepted")
	}
	for _, minor := range []int64{0, -5} {
		if _, err := rate.Raw(minor); err == nil {
			t.Errorf("Raw(%d) accepted", minor)
		}
	}
	// A rate finer than one raw per minor unit cannot price every order exactly.
	if _, err := ParseRate("0.000000000000000000000000000001"); err == nil {
		t.Fatal("a rate that is not whole raw per minor unit was accepted")
	}
	if _, err := ParseRate("0"); err == nil {
		t.Fatal("a zero rate was accepted")
	}
	if _, err := (Rate{}).Raw(100); err == nil {
		t.Fatal("an unset rate priced an order")
	}
}
