package discovery

import "testing"

func TestCheckTarget(t *testing.T) {
	for _, ok := range []string{"192.168.1.0/24", "10.1.2.0/22", "172.16.5.7/24"} {
		if _, err := CheckTarget(ok); err != nil {
			t.Errorf("%s rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"8.8.8.0/24", "10.0.0.0/8", "192.168.0.0/16", "fd00::/64", "nonsense", "0.0.0.0/0"} {
		if _, err := CheckTarget(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestIdentify(t *testing.T) {
	cases := []struct{ ua, mac, vendor, model string }{
		{"Yealink SIP-T46U 108.86.0.20", "", "yealink", "T46U"},
		{"Grandstream GXP2170 1.0.11.3", "", "grandstream", "GXP2170"},
		{"PolycomVVX-VVX_450-UA/6.4.0", "", "poly", "VVX 450"},
		{"", "000b82aabbcc", "grandstream", ""},
		{"Unknown", "", "generic", ""},
	}
	for _, c := range cases {
		v, m := Identify(c.ua, c.mac)
		if v != c.vendor || m != c.model {
			t.Errorf("Identify(%q,%q) = %q,%q want %q,%q", c.ua, c.mac, v, m, c.vendor, c.model)
		}
	}
}

func TestParseUA(t *testing.T) {
	pkt := []byte("SIP/2.0 200 OK\r\nVia: x\r\nUser-Agent: Yealink SIP-T54W\x07 96.86\r\n\r\n")
	if ua := parseUA(pkt); ua != "Yealink SIP-T54W 96.86" {
		t.Errorf("got %q", ua)
	}
	if parseUA([]byte("INVITE sip:x SIP/2.0\r\nUser-Agent: evil\r\n")) != "" {
		t.Error("parsed a non-response")
	}
}
