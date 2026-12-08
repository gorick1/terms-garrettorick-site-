package store

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// Every value that can end up in an Asterisk config file, a dialplan
// application argument, a provisioning file or an AMI header is checked
// against one of these allow-lists. None of them admit CR, LF, ';', ',',
// '[', ']', '"', '$', '{', '}', '(', ')' or '\' unless explicitly noted.
var (
	reID       = regexp.MustCompile(`^[a-f0-9]{16}$`)
	reExtNum   = regexp.MustCompile(`^[0-9]{2,6}$`)
	reName     = regexp.MustCompile(`^[A-Za-z0-9 ._'&-]{1,40}$`)
	reLabel    = regexp.MustCompile(`^[A-Za-z0-9 ._'&/-]{0,24}$`)
	reSecret   = regexp.MustCompile(`^[A-Za-z0-9!@%^*_+=.~-]{12,64}$`)
	reUser     = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)
	reHost     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	rePattern  = regexp.MustCompile(`^[0-9XNZxnz.!*#+\-\[\]]{1,32}$`)
	reFeature  = regexp.MustCompile(`^[*#]?[0-9*#]{1,7}$`)
	reCID      = regexp.MustCompile(`^\+?[0-9]{2,20}$`)
	reDialNum  = regexp.MustCompile(`^\+?[0-9*#]{1,32}$`)
	rePIN      = regexp.MustCompile(`^[0-9]{4,10}$`)
	reEmail    = regexp.MustCompile(`^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,190}\.[A-Za-z]{2,24}$`)
	reMAC      = regexp.MustCompile(`^[0-9a-f]{12}$`)
	reHdrName  = regexp.MustCompile(`^X-[A-Za-z0-9-]{1,40}$`)
	reHdrValue = regexp.MustCompile(`^[A-Za-z0-9 ._:@=+/-]{0,128}$`)
	reModel    = regexp.MustCompile(`^[A-Za-z0-9 ._/-]{0,40}$`)
	reUA       = regexp.MustCompile(`^[\x20-\x7e]{0,160}$`)
	reLanguage = regexp.MustCompile(`^[a-z]{2}(_[A-Z]{2})?$`)
	reDigit    = regexp.MustCompile(`^[0-9*#]$`)
	reProvUser = regexp.MustCompile(`^[a-z0-9]{6,32}$`)
	reProvPass = regexp.MustCompile(`^[A-Za-z0-9]{16,64}$`)
	reHHMM     = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	reKeyValue = regexp.MustCompile(`^[0-9*#+]{0,32}$`)
)

var (
	AllowedCodecs  = []string{"ulaw", "alaw", "g722", "opus", "g729", "gsm"}
	TrunkKinds     = []string{"telnyx", "ai", "homeassistant", "generic"}
	Transports     = []string{"udp", "tcp", "tls"}
	Vendors        = []string{"yealink", "grandstream", "poly", "generic"}
	KeyTypes       = []string{"none", "line", "blf", "speeddial", "park", "dtmf", "voicemail", "dnd"}
	DestTypes      = []string{"extension", "ringgroup", "voicemail", "trunk", "playback", "wakeup", "hangup", "moh"}
	FeatureActions = []string{"vm_own", "vm_any", "wakeup", "echo", "pickup", "dnd", "dest"}
	MediaCats      = []string{"moh", "prompt", "wakeup", "greeting"}
	MenuActions    = []string{"character", "menu", "review", "cancel_all", "hangup"}
	Repeats        = []string{"once", "daily", "weekdays"}
	CallStatuses   = []string{"scheduled", "calling", "done", "missed", "cancelled"}
)

// PhoneSettings is the allow-list of per-phone settings and the pattern
// each value must match.
var PhoneSettings = map[string]*regexp.Regexp{
	"timezone":         regexp.MustCompile(`^[A-Za-z_]{1,20}(/[A-Za-z_+-]{1,30}){0,2}$`),
	"ntp_server":       reHost,
	"backlight_time":   regexp.MustCompile(`^[0-9]{1,5}$`),
	"ringtone":         regexp.MustCompile(`^[1-8]$`),
	"language":         regexp.MustCompile(`^(English|French|German|Spanish|Italian|Portuguese)$`),
	"time_format":      regexp.MustCompile(`^(12|24)$`),
	"screensaver_wait": regexp.MustCompile(`^[0-9]{1,5}$`),
	"admin_password":   regexp.MustCompile(`^[A-Za-z0-9!@%^*_+=.~-]{8,32}$`),
	"auto_answer":      regexp.MustCompile(`^(0|1)$`),
	"web_ui":           regexp.MustCompile(`^(0|1)$`),
}

func in(v string, list []string) bool {
	for _, s := range list {
		if v == s {
			return true
		}
	}
	return false
}

type verr struct{ errs []string }

func (v *verr) add(format string, a ...any) { v.errs = append(v.errs, fmt.Sprintf(format, a...)) }
func (v *verr) check(ok bool, format string, a ...any) {
	if !ok {
		v.add(format, a...)
	}
}
func (v *verr) err() error {
	if len(v.errs) == 0 {
		return nil
	}
	if len(v.errs) > 8 {
		v.errs = append(v.errs[:8], fmt.Sprintf("…and %d more", len(v.errs)-8))
	}
	return &ValidationError{Msg: strings.Join(v.errs, "; ")}
}

// ValidationError is returned for bad input; its message is safe to show users.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func IsValidation(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

func ValidHost(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.IsValid() && a.Zone() == ""
	}
	return reHost.MatchString(h) && !strings.Contains(h, "..")
}

func ValidMAC(m string) bool     { return reMAC.MatchString(m) }
func ValidExtNum(n string) bool  { return reExtNum.MatchString(n) }
func ValidDialNum(n string) bool { return reDialNum.MatchString(n) }
func ValidID(id string) bool     { return reID.MatchString(id) }

// NormalizeMAC lower-cases and strips separators. Returns "" if invalid.
func NormalizeMAC(m string) string {
	m = strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(m)))
	if !reMAC.MatchString(m) {
		return ""
	}
	return m
}

func validMatch(m string) bool {
	if _, err := netip.ParsePrefix(m); err == nil {
		return true
	}
	return ValidHost(m)
}

// Validate checks the complete state for internal consistency and safety.
func (s *State) Validate() error {
	v := &verr{}
	ids := map[string]string{} // id -> kind, to catch duplicates and resolve refs
	addID := func(kind, id string) {
		if !reID.MatchString(id) {
			v.add("%s has invalid id", kind)
			return
		}
		if _, dup := ids[id]; dup {
			v.add("duplicate id %s", id)
		}
		ids[id] = kind
	}
	numbers := map[string]string{} // dialable numbers/codes -> owner name, for collisions
	claim := func(num, owner string) {
		if prev, ok := numbers[num]; ok {
			v.add("%s %q is already used by %s", owner, num, prev)
			return
		}
		numbers[num] = owner
	}

	st := s.Settings
	v.check(st.PBXHost == "" || ValidHost(st.PBXHost), "PBX host is not a valid host name or IP")
	v.check(st.ExternalAddress == "" || ValidHost(st.ExternalAddress), "external address is not a valid host name or IP")
	v.check(st.SIPPort >= 1024 && st.SIPPort <= 65535, "SIP port must be 1024-65535")
	v.check(st.RingSeconds >= 5 && st.RingSeconds <= 300, "ring time must be 5-300 seconds")
	v.check(reLanguage.MatchString(st.Language), "language must look like en or en_US")
	v.check(st.VMMaxMessages >= 1 && st.VMMaxMessages <= 9999, "voicemail max messages must be 1-9999")
	v.check(st.VMMaxSeconds >= 10 && st.VMMaxSeconds <= 3600, "voicemail max length must be 10-3600 seconds")
	v.check(st.VMFromEmail == "" || reEmail.MatchString(st.VMFromEmail), "voicemail from address is not a valid e-mail")
	for _, n := range st.LocalNets {
		_, err := netip.ParsePrefix(n)
		v.check(err == nil, "local network %q is not a CIDR", n)
	}
	if st.HAWebhookURL != "" {
		u, err := url.Parse(st.HAWebhookURL)
		v.check(err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && ValidHost(u.Hostname()) &&
			strings.HasPrefix(u.Path, "/api/webhook/") && len(st.HAWebhookURL) < 300,
			"Home Assistant webhook must be http(s)://host[:port]/api/webhook/<id>")
	}

	for _, u := range s.Users {
		addID("user", u.ID)
		v.check(regexp.MustCompile(`^[a-z0-9._-]{3,32}$`).MatchString(u.Username), "username %q invalid", u.Username)
		v.check(strings.HasPrefix(u.PasswordHash, "$argon2id$"), "user %q has no password hash", u.Username)
	}

	// Media and MOH first so references can be resolved.
	for _, m := range s.Media {
		addID("media", m.ID)
		v.check(len(m.Name) > 0 && len(m.Name) <= 80 && reUA.MatchString(m.Name), "media name invalid")
		v.check(in(m.Category, MediaCats), "media category invalid")
	}
	for _, c := range s.MOHClasses {
		addID("moh", c.ID)
		v.check(reName.MatchString(c.Name), "hold music name %q invalid (letters, numbers, space . _ ' & -)", c.Name)
		for _, mid := range c.Media {
			v.check(ids[mid] == "media", "hold music %q references unknown file", c.Name)
		}
	}
	v.check(st.DefaultMOH == "" || ids[st.DefaultMOH] == "moh", "default hold music class not found")

	for _, e := range s.Extensions {
		addID("extension", e.ID)
		v.check(reExtNum.MatchString(e.Number), "extension number %q must be 2-6 digits", e.Number)
		claim(e.Number, "extension "+e.Name)
		v.check(reName.MatchString(e.Name), "extension %s name invalid (letters, numbers, space . _ ' & -)", e.Number)
		v.check(reSecret.MatchString(e.Secret), "extension %s SIP secret must be 12-64 chars of A-Z a-z 0-9 !@%%^*_+=.~-", e.Number)
		v.check(len(e.Codecs) > 0, "extension %s needs at least one codec", e.Number)
		for _, c := range e.Codecs {
			v.check(in(c, AllowedCodecs), "extension %s codec %q not allowed", e.Number, c)
		}
		v.check(e.MaxContacts >= 1 && e.MaxContacts <= 10, "extension %s max contacts must be 1-10", e.Number)
		v.check(e.CallerIDNum == "" || reCID.MatchString(e.CallerIDNum), "extension %s caller ID must be digits", e.Number)
		if e.Voicemail {
			v.check(rePIN.MatchString(e.VMPin), "extension %s voicemail PIN must be 4-10 digits", e.Number)
		}
		v.check(e.Email == "" || reEmail.MatchString(e.Email), "extension %s e-mail invalid", e.Number)
		v.check(e.MOHClass == "" || ids[e.MOHClass] == "moh", "extension %s hold music not found", e.Number)
		v.check(e.PickupGroup >= 0 && e.PickupGroup <= 63, "extension %s pickup group must be 0-63", e.Number)
	}
	extByID := map[string]bool{}
	for _, e := range s.Extensions {
		extByID[e.ID] = true
	}

	for _, t := range s.Trunks {
		addID("trunk", t.ID)
		v.check(reName.MatchString(t.Name), "trunk name %q invalid", t.Name)
		v.check(in(t.Kind, TrunkKinds), "trunk %s kind invalid", t.Name)
		v.check(ValidHost(t.Host), "trunk %s host invalid", t.Name)
		v.check(t.Port >= 1 && t.Port <= 65535, "trunk %s port invalid", t.Name)
		v.check(in(t.Transport, Transports), "trunk %s transport invalid", t.Name)
		v.check(t.Username == "" || reUser.MatchString(t.Username), "trunk %s username invalid", t.Name)
		v.check(t.Secret == "" || reSecret.MatchString(t.Secret), "trunk %s secret must be 12-64 chars of A-Z a-z 0-9 !@%%^*_+=.~-", t.Name)
		v.check(!t.Register || (t.Username != "" && t.Secret != ""), "trunk %s needs a username and secret to register", t.Name)
		v.check(t.FromDomain == "" || ValidHost(t.FromDomain), "trunk %s from-domain invalid", t.Name)
		v.check(t.CallerIDNum == "" || reCID.MatchString(t.CallerIDNum), "trunk %s caller ID invalid", t.Name)
		v.check(len(t.Match) <= 16, "trunk %s has too many match entries", t.Name)
		for _, m := range t.Match {
			v.check(validMatch(m), "trunk %s match %q is not an IP, CIDR or host", t.Name, m)
		}
		v.check(len(t.Headers) <= 8, "trunk %s has too many headers", t.Name)
		for _, h := range t.Headers {
			v.check(reHdrName.MatchString(h.Name), "trunk %s header name must start with X- (%q)", t.Name, h.Name)
			v.check(reHdrValue.MatchString(h.Value), "trunk %s header %s value has unsupported characters", t.Name, h.Name)
		}
		v.check(len(t.Codecs) > 0, "trunk %s needs at least one codec", t.Name)
		for _, c := range t.Codecs {
			v.check(in(c, AllowedCodecs), "trunk %s codec %q not allowed", t.Name, c)
		}
	}

	checkDest := func(where string, d *Dest) {
		if d == nil {
			v.add("%s needs a destination", where)
			return
		}
		if !in(d.Type, DestTypes) {
			v.add("%s destination type invalid", where)
			return
		}
		want := map[string]string{"extension": "extension", "voicemail": "extension", "ringgroup": "ringgroup",
			"trunk": "trunk", "playback": "media", "moh": "moh"}[d.Type]
		if want != "" {
			v.check(ids[d.Target] == want, "%s destination %s not found", where, d.Type)
		} else {
			v.check(d.Target == "", "%s destination target must be empty", where)
		}
		if d.Type == "trunk" {
			v.check(reDialNum.MatchString(d.Number), "%s needs a number to dial on the trunk", where)
		} else {
			v.check(d.Number == "", "%s destination number must be empty", where)
		}
	}

	for _, r := range s.RingGroups {
		addID("ringgroup", r.ID)
		v.check(reExtNum.MatchString(r.Number), "ring group number %q must be 2-6 digits", r.Number)
		claim(r.Number, "ring group "+r.Name)
		v.check(reName.MatchString(r.Name), "ring group name %q invalid", r.Name)
		v.check(len(r.Members) >= 1 && len(r.Members) <= 64, "ring group %s needs 1-64 members", r.Name)
		for _, m := range r.Members {
			v.check(extByID[m], "ring group %s member not found", r.Name)
		}
		v.check(r.RingSeconds >= 5 && r.RingSeconds <= 300, "ring group %s ring time must be 5-300", r.Name)
	}
	for _, r := range s.RingGroups {
		if r.Failover != nil {
			checkDest("ring group "+r.Name, r.Failover)
		}
	}

	for _, r := range s.OutboundRoutes {
		addID("outbound", r.ID)
		v.check(reName.MatchString(r.Name), "outbound route name %q invalid", r.Name)
		v.check(len(r.Patterns) >= 1 && len(r.Patterns) <= 32, "outbound route %s needs 1-32 patterns", r.Name)
		for _, p := range r.Patterns {
			v.check(rePattern.MatchString(p) && strings.Count(p, "[") == strings.Count(p, "]"), "outbound route %s pattern %q invalid", r.Name, p)
		}
		v.check(r.Strip >= 0 && r.Strip <= 10, "outbound route %s strip must be 0-10", r.Name)
		v.check(r.Prepend == "" || reKeyValue.MatchString(r.Prepend), "outbound route %s prepend must be digits/+", r.Name)
		v.check(len(r.Trunks) >= 1 && len(r.Trunks) <= 8, "outbound route %s needs 1-8 trunks", r.Name)
		for _, t := range r.Trunks {
			v.check(ids[t] == "trunk", "outbound route %s trunk not found", r.Name)
		}
	}
	dids := map[string]bool{}
	for _, r := range s.InboundRoutes {
		addID("inbound", r.ID)
		v.check(reName.MatchString(r.Name), "inbound route name %q invalid", r.Name)
		v.check(r.DID == "any" || reCID.MatchString(r.DID), "inbound route %s DID must be digits or 'any'", r.Name)
		v.check(!dids[r.DID], "inbound DID %s used twice", r.DID)
		dids[r.DID] = true
		d := r.Dest
		checkDest("inbound route "+r.Name, &d)
		v.check(d.Type != "wakeup", "inbound route %s cannot go to wake-up (internal only)", r.Name)
	}

	for _, f := range s.FeatureCodes {
		addID("feature", f.ID)
		v.check(reFeature.MatchString(f.Code), "feature code %q must be 1-8 of 0-9 * #", f.Code)
		v.check(reName.MatchString(f.Name), "feature code name %q invalid", f.Name)
		v.check(in(f.Action, FeatureActions), "feature code %s action invalid", f.Code)
		if f.Enabled {
			claim(f.Code, "feature code "+f.Name)
		}
		if f.Action == "dest" {
			checkDest("feature code "+f.Code, f.Dest)
		} else {
			v.check(f.Dest == nil, "feature code %s must not have a destination", f.Code)
		}
	}
	// A feature code must not be a prefix-collision with extensions either
	// (Asterisk would wait for more digits). Only exact collisions are errors.

	for _, kp := range s.KeyProfiles {
		addID("keyprofile", kp.ID)
		v.check(reName.MatchString(kp.Name), "key profile name %q invalid", kp.Name)
		checkKeys(v, "key profile "+kp.Name, kp.Keys)
	}
	for _, sp := range s.SettingProfiles {
		addID("settingprofile", sp.ID)
		v.check(reName.MatchString(sp.Name), "setting profile name %q invalid", sp.Name)
		for k, val := range sp.Settings {
			re, ok := PhoneSettings[k]
			if !ok {
				v.add("setting profile %s: unknown setting %q", sp.Name, k)
				continue
			}
			v.check(re.MatchString(val), "setting profile %s: %s value invalid", sp.Name, k)
		}
	}
	macs := map[string]bool{}
	for _, p := range s.Phones {
		addID("phone", p.ID)
		v.check(p.Name == "" || reName.MatchString(p.Name), "phone name %q invalid", p.Name)
		v.check(reMAC.MatchString(p.MAC), "phone MAC %q invalid", p.MAC)
		v.check(!macs[p.MAC], "phone MAC %s added twice", p.MAC)
		macs[p.MAC] = true
		v.check(in(p.Vendor, Vendors), "phone %s vendor invalid", p.MAC)
		v.check(reModel.MatchString(p.Model), "phone %s model invalid", p.MAC)
		if p.IP != "" {
			_, err := netip.ParseAddr(p.IP)
			v.check(err == nil, "phone %s IP invalid", p.MAC)
		}
		v.check(p.ExtensionID == "" || extByID[p.ExtensionID], "phone %s extension not found", p.MAC)
		v.check(p.KeyProfileID == "" || ids[p.KeyProfileID] == "keyprofile", "phone %s key profile not found", p.MAC)
		v.check(p.SettingProfileID == "" || ids[p.SettingProfileID] == "settingprofile", "phone %s setting profile not found", p.MAC)
		checkKeys(v, "phone "+p.MAC, p.KeyOverrides)
	}
	for _, d := range s.Discovered {
		addID("discovered", d.ID)
		v.check(d.MAC == "" || reMAC.MatchString(d.MAC), "discovered MAC invalid")
		v.check(reUA.MatchString(d.UserAgent) && reModel.MatchString(d.Model), "discovered device text invalid")
	}

	w := s.Wakeup
	v.check(w.SnoozeMinutes >= 1 && w.SnoozeMinutes <= 60, "wake-up snooze must be 1-60 minutes")
	v.check(w.MaxAttempts >= 1 && w.MaxAttempts <= 10, "wake-up attempts must be 1-10")
	v.check(w.RetryMinutes >= 1 && w.RetryMinutes <= 60, "wake-up retry interval must be 1-60 minutes")
	v.check(w.RingSeconds >= 10 && w.RingSeconds <= 120, "wake-up ring time must be 10-120 seconds")
	v.check(w.CallerIDName == "" || reName.MatchString(w.CallerIDName), "wake-up caller name invalid")
	mediaRef := func(where, id string) {
		v.check(id == "" || ids[id] == "media", "%s recording not found", where)
	}
	p := w.Prompts
	for name, id := range map[string]string{"enter time": p.EnterTime, "am/pm": p.AMPM, "repeat": p.Repeat,
		"confirmed": p.Confirmed, "cancelled": p.Cancelled, "invalid": p.Invalid, "none set": p.NoneSet,
		"goodbye": p.Goodbye, "wake menu": p.WakeMenu} {
		mediaRef("wake-up prompt "+name, id)
	}
	for _, c := range w.Characters {
		addID("character", c.ID)
		v.check(reName.MatchString(c.Name), "character name %q invalid", c.Name)
		for name, id := range map[string]string{"intro": c.Intro, "ask time": c.AskTime, "confirm": c.Confirm,
			"wake": c.Wake, "snooze": c.Snooze, "goodbye": c.Goodbye} {
			mediaRef("character "+c.Name+" "+name, id)
		}
	}
	for _, m := range w.Menus {
		addID("menu", m.ID)
	}
	for _, m := range w.Menus {
		v.check(reName.MatchString(m.Name), "menu name %q invalid", m.Name)
		mediaRef("menu "+m.Name+" greeting", m.Greeting)
		v.check(len(m.Options) <= 12, "menu %s has too many options", m.Name)
		digits := map[string]bool{}
		for _, o := range m.Options {
			v.check(reDigit.MatchString(o.Digit), "menu %s option digit invalid", m.Name)
			v.check(!digits[o.Digit], "menu %s uses digit %s twice", m.Name, o.Digit)
			digits[o.Digit] = true
			v.check(in(o.Action, MenuActions), "menu %s option action invalid", m.Name)
			switch o.Action {
			case "character":
				v.check(ids[o.Target] == "character", "menu %s option %s character not found", m.Name, o.Digit)
			case "menu":
				v.check(ids[o.Target] == "menu", "menu %s option %s submenu not found", m.Name, o.Digit)
			default:
				v.check(o.Target == "", "menu %s option %s must not have a target", m.Name, o.Digit)
			}
		}
	}
	v.check(w.RootMenu == "" || ids[w.RootMenu] == "menu", "wake-up root menu not found")
	for _, c := range s.WakeupCalls {
		addID("wakeupcall", c.ID)
		v.check(extByID[c.ExtensionID], "wake-up call extension not found")
		v.check(c.CharacterID == "" || ids[c.CharacterID] == "character", "wake-up call character not found")
		v.check(in(c.Repeat, Repeats), "wake-up call repeat invalid")
		v.check(in(c.Status, CallStatuses), "wake-up call status invalid")
		v.check(!c.At.IsZero(), "wake-up call needs a time")
		v.check(reHHMM.MatchString(c.Time), "wake-up call time must be HH:MM")
	}

	v.check(reProvUser.MatchString(s.Provisioning.Username) && reProvPass.MatchString(s.Provisioning.Password),
		"provisioning credentials invalid")
	return v.err()
}

func checkKeys(v *verr, where string, keys []Key) {
	v.check(len(keys) <= 64, "%s has too many keys", where)
	for i, k := range keys {
		v.check(in(k.Type, KeyTypes), "%s key %d type invalid", where, i+1)
		v.check(reLabel.MatchString(k.Label), "%s key %d label invalid (max 24 chars)", where, i+1)
		switch k.Type {
		case "blf", "speeddial", "park", "dtmf":
			v.check(k.Value != "" && reKeyValue.MatchString(k.Value), "%s key %d value must be digits * # +", where, i+1)
		default:
			v.check(k.Value == "", "%s key %d must not have a value", where, i+1)
		}
	}
}
