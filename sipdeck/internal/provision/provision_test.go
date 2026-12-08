package provision

import (
	"encoding/xml"
	"strings"
	"testing"

	"github.com/gorick1/sipdeck/internal/store"
)

func input(vendor string) Input {
	return Input{
		Phone:    store.Phone{MAC: "805ec0112233", Vendor: vendor},
		Ext:      store.Extension{Number: "100", Name: "Kitchen & Co", Secret: "Abc123Abc123Abc"},
		Keys:     []store.Key{{Type: "blf", Value: "101"}, {Type: "speeddial", Value: "*200", Label: "AI"}},
		Settings: map[string]string{"timezone": "America/New_York", "admin_password": "PhoneAdmin99"},
		Server:   "192.168.1.10", Port: 5060, VMCode: "*97",
		Names: map[string]string{"101": "Bedroom"},
	}
}

func TestYealink(t *testing.T) {
	out, _ := Render(input("yealink"))
	for _, want := range []string{"account.1.user_name = 100", "account.1.password = Abc123Abc123Abc", "linekey.1.type = 16",
		"linekey.1.label = Bedroom", "linekey.2.type = 13", "local_time.time_zone = -5", "static.security.user_password = admin:PhoneAdmin99"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	in := input("yealink")
	in.Ext.Name = "x\naccount.2.enable = 1"
	out, _ = Render(in)
	if strings.Contains(out, "account.2.enable") {
		t.Error("newline injection reached Yealink config")
	}
}

func TestXMLVendorsAreWellFormed(t *testing.T) {
	for _, v := range []string{"grandstream", "poly"} {
		in := input(v)
		in.Ext.Name = `Evil"/><x a="`
		out, _ := Render(in)
		if err := xml.Unmarshal([]byte(out), new(any)); err != nil {
			// xml.Unmarshal into any isn't supported; walk tokens instead.
			d := xml.NewDecoder(strings.NewReader(out))
			for {
				_, err := d.Token()
				if err != nil {
					if err.Error() != "EOF" {
						t.Errorf("%s: malformed XML: %v", v, err)
					}
					break
				}
			}
		}
		if strings.Contains(out, `<x a=`) {
			t.Errorf("%s: markup injection", v)
		}
	}
}
