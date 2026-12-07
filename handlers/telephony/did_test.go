package telephony

import "testing"

func TestMatchDIDBrazilMobile(t *testing.T) {
	const addr = "+5511987654321"
	const region = "BR"
	cases := []struct {
		dialed string
		want   bool
	}{
		{"+5511987654321", true},
		{"5511987654321", true},
		{"11987654321", true},
		{"011987654321", true},
		{"005511987654321", true},
		{"(11) 98765-4321", true},
		{"+11987654321", true},
		{"1187654321", true},
		{"01187654321", true},
		{"1198765432", false},
		{"+15551234567", false},
		{"", false},
		{"---", false},
	}
	for _, tc := range cases {
		if got := matchDID(addr, region, tc.dialed); got != tc.want {
			t.Errorf("matchDID(%q, BR, %q) = %v, want %v", addr, tc.dialed, got, tc.want)
		}
	}
}

func TestMatchDIDBrazilLandline(t *testing.T) {
	const addr = "+551121484999"
	if !matchDID(addr, "BR", "1121484999") {
		t.Fatal("national landline should match")
	}
	if !matchDID(addr, "BR", "01121484999") {
		t.Fatal("trunk landline should match")
	}
	// must not invent a mobile 9
	if matchDID(addr, "BR", "11921484999") {
		t.Fatal("inserted 9 must not match a landline")
	}
}

func TestMatchDIDUS(t *testing.T) {
	const addr = "+15551234567"
	if !matchDID(addr, "US", "+15551234567") {
		t.Fatal("E.164 should match")
	}
	if !matchDID(addr, "US", "15551234567") {
		t.Fatal("country code without plus should match")
	}
	if !matchDID(addr, "US", "5551234567") {
		t.Fatal("national US should match")
	}
	if matchDID(addr, "US", "11987654321") {
		t.Fatal("Brazilian national must not match a US channel")
	}
}

func TestMatchDIDEmptyCountry(t *testing.T) {
	const addr = "+5511987654321"
	if !matchDID(addr, "", "+5511987654321") {
		t.Fatal("complete E.164 should match with empty country")
	}
	if !matchDID(addr, "", "5511987654321") {
		t.Fatal("digits with country code should match with empty country")
	}
	if matchDID(addr, "", "11987654321") {
		t.Fatal("national format must not match with empty country")
	}
}

func TestMatchDIDItalyLandlineLeadingZero(t *testing.T) {
	const addr = "+390612345678"
	if !matchDID(addr, "IT", "0612345678") {
		t.Fatal("Italian NSN with leading 0 should match")
	}
	if !matchDID(addr, "IT", "+390612345678") {
		t.Fatal("Italian E.164 should match")
	}
}

func TestMatchDIDBrazilCarrierPrefix(t *testing.T) {
	const addr = "+5511987654321"
	if !matchDID(addr, "BR", "01511987654321") {
		t.Fatal("0 + carrier + DDD + number should match")
	}
}

func TestCanonBrazilianNinthDigit(t *testing.T) {
	if got, want := canon("+551187654321"), "+5511987654321"; got != want {
		t.Fatalf("canon(mobile without 9) = %q, want %q", got, want)
	}
	if got, want := canon("+5511987654321"), "+5511987654321"; got != want {
		t.Fatalf("canon(mobile with 9) = %q, want %q", got, want)
	}
	if got, want := canon("+551121484999"), "+551121484999"; got != want {
		t.Fatalf("canon(landline) = %q, want %q", got, want)
	}
}
