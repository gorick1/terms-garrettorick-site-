package gen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorick1/sipdeck/internal/store"
)

// Sample builds a realistic state used by tests and the Asterisk smoke test.
func Sample() *store.State {
	st := store.Defaults()
	e1 := store.Extension{ID: store.NewID(), Number: "100", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"g722", "ulaw"},
		MaxContacts: 2, Outbound: true, Voicemail: true, VMPin: "4321", Email: "me@example.com", PickupGroup: 1}
	e2 := store.Extension{ID: store.NewID(), Number: "101", Name: "Bedroom O'Neil", Secret: "Zyxwvuts9876abc", Codecs: []string{"ulaw"},
		MaxContacts: 1, Voicemail: false}
	st.Extensions = []store.Extension{e1, e2}
	m := store.Media{ID: store.NewID(), Name: "song.mp3", Category: "moh", Seconds: 3}
	st.Media = []store.Media{m}
	moh := store.MOHClass{ID: store.NewID(), Name: "Jazz", Shuffle: true, Media: []string{m.ID}}
	st.MOHClasses = []store.MOHClass{moh}
	st.Settings.DefaultMOH = moh.ID
	tel := store.Trunk{ID: store.NewID(), Name: "Telnyx", Kind: "telnyx", Host: "sip.telnyx.com", Port: 5060, Transport: "udp",
		Username: "myuser", Secret: "SuperSecret123", Register: true, E164: true, CallerIDNum: "+15551234567",
		Match: []string{"192.76.120.0/24", "64.16.250.0/24"}, Codecs: []string{"ulaw", "g722"}, Enabled: true}
	ai := store.Trunk{ID: store.NewID(), Name: "AI Agent", Kind: "ai", Host: "agent.example.com", Port: 5061, Transport: "tls",
		Headers: []store.Header{{Name: "X-Agent-Id", Value: "concierge-1"}}, Codecs: []string{"ulaw"}, Enabled: true}
	ha := store.Trunk{ID: store.NewID(), Name: "Home Assistant", Kind: "homeassistant", Host: "192.168.1.20", Port: 5060, Transport: "udp",
		Codecs: []string{"ulaw"}, Enabled: true}
	st.Trunks = []store.Trunk{tel, ai, ha}
	st.OutboundRoutes = []store.OutboundRoute{{ID: store.NewID(), Name: "US", Patterns: []string{"NXXNXXXXXX", "1NXXNXXXXXX", "+1NXXNXXXXXX"}, Trunks: []string{tel.ID}},
		{ID: store.NewID(), Name: "Emergency", Patterns: []string{"911"}, Trunks: []string{tel.ID}}}
	rg := store.RingGroup{ID: store.NewID(), Number: "600", Name: "Everyone", Members: []string{e1.ID, e2.ID}, RingSeconds: 20,
		Failover: &store.Dest{Type: "voicemail", Target: e1.ID}}
	st.RingGroups = []store.RingGroup{rg}
	st.InboundRoutes = []store.InboundRoute{{ID: store.NewID(), Name: "Main", DID: "+15551234567", Dest: store.Dest{Type: "ringgroup", Target: rg.ID}},
		{ID: store.NewID(), Name: "Other", DID: "any", Dest: store.Dest{Type: "trunk", Target: ai.ID, Number: "concierge"[:0] + "100"}}}
	st.FeatureCodes = append(st.FeatureCodes,
		store.FeatureCode{ID: store.NewID(), Code: "*200", Name: "Ask the AI", Action: "dest", Enabled: true, Dest: &store.Dest{Type: "trunk", Target: ai.ID, Number: "100"}},
		store.FeatureCode{ID: store.NewID(), Code: "*300", Name: "Home Assistant", Action: "dest", Enabled: true, Dest: &store.Dest{Type: "trunk", Target: ha.ID, Number: "100"}},
		store.FeatureCode{ID: store.NewID(), Code: "*301", Name: "Jingle", Action: "dest", Enabled: true, Dest: &store.Dest{Type: "playback", Target: m.ID}},
	)
	return st
}

func TestRenderSample(t *testing.T) {
	st := Sample()
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	files, err := Render(st, Paths{SoundsDir: "/var/lib/asterisk/sounds/sipdeck", AGIAddr: "127.0.0.1:4573"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[100]", "type=registration", "PJSIP_HEADER(add,X-Agent-Id)=concierge-1", "sort=random", "100 => 4321,Kitchen"} {
		found := false
		for _, c := range files {
			if strings.Contains(c, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %q in output", want)
		}
	}
	if dir := os.Getenv("SIPDECK_DUMP"); dir != "" {
		for n, c := range files {
			os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644)
		}
	}
}

func TestRendererRejectsInjection(t *testing.T) {
	st := Sample()
	// Bypass the store validation on purpose: the renderer must still refuse.
	for _, bad := range []string{"x\n[evil]", "a;b", "${SHELL(id)}", "q\"r"} {
		st.Extensions[0].Name = bad
		if _, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573"}); err == nil {
			t.Errorf("renderer accepted %q", bad)
		}
	}
	st = Sample()
	st.Trunks[1].Headers[0].Value = "a,b)"
	if _, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573"}); err == nil {
		t.Error("renderer accepted header injection")
	}
}

func TestValidationRejectsInjection(t *testing.T) {
	cases := []func(*store.State){
		func(s *store.State) { s.Extensions[0].Name = "Bob\n[x]" },
		func(s *store.State) { s.Extensions[0].Secret = "short" },
		func(s *store.State) { s.Extensions[0].Secret = "abcdefghijkl;x" },
		func(s *store.State) { s.Extensions[0].Number = "1a" },
		func(s *store.State) { s.Trunks[0].Host = "evil.com\nmatch=0.0.0.0/0" },
		func(s *store.State) { s.Trunks[1].Headers[0].Name = "Via" },
		func(s *store.State) { s.OutboundRoutes[0].Patterns[0] = "X,1,System(id)" },
		func(s *store.State) { s.FeatureCodes[0].Code = "*9(" },
		func(s *store.State) {
			s.FeatureCodes[0].Code = s.Extensions[0].Number
			s.FeatureCodes[0].Action = "echo"
		},
		func(s *store.State) { s.Extensions[0].VMPin = "12" },
		func(s *store.State) { s.Settings.HAWebhookURL = "file:///etc/passwd" },
		func(s *store.State) {
			s.InboundRoutes[0].Dest = store.Dest{Type: "extension", Target: "0000000000000000"}
		},
	}
	for i, mut := range cases {
		st := Sample()
		mut(st)
		if err := st.Validate(); err == nil {
			t.Errorf("case %d: invalid state accepted", i)
		}
	}
}
