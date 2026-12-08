package web

import (
	"bufio"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorick1/sipdeck/internal/auth"
	"github.com/gorick1/sipdeck/internal/discovery"
	"github.com/gorick1/sipdeck/internal/media"
	"github.com/gorick1/sipdeck/internal/provision"
	"github.com/gorick1/sipdeck/internal/store"
)

// Telnyx SIP signalling ranges (editable per trunk in the UI).
var telnyxMatch = []string{"192.76.120.0/24", "64.16.250.0/24", "185.246.41.0/24", "103.115.244.0/24"}

func (s *Server) routes() {
	a := s.authed
	s.mux.HandleFunc("POST /api/logout", a(s.handleLogout))
	s.mux.HandleFunc("POST /api/password", a(s.handlePassword))
	s.mux.HandleFunc("GET /api/status", a(s.handleStatus))
	s.mux.HandleFunc("POST /api/apply", a(s.handleApply))
	s.mux.HandleFunc("GET /api/settings", a(s.handleGetSettings))
	s.mux.HandleFunc("PUT /api/settings", a(s.handlePutSettings))
	s.mux.HandleFunc("GET /api/provisioning", a(s.handleProvInfo))
	s.mux.HandleFunc("POST /api/provisioning/rotate", a(s.handleProvRotate))
	s.mux.HandleFunc("POST /api/extensions/{id}/reveal", a(s.handleRevealSecret))

	s.mux.HandleFunc("GET /api/discovery", a(s.handleDiscoveryList))
	s.mux.HandleFunc("POST /api/discovery/scan", a(s.handleScan))
	s.mux.HandleFunc("POST /api/discovery/{id}/adopt", a(s.handleAdopt))
	s.mux.HandleFunc("POST /api/discovery/{id}/ignore", a(s.handleIgnore))
	s.mux.HandleFunc("POST /api/phones/bulk", a(s.handlePhonesBulk))
	s.mux.HandleFunc("POST /api/phones/{id}/resync", a(s.handleResync))
	s.mux.HandleFunc("GET /api/phones/{id}/config", a(s.handlePhoneConfig))

	s.mux.HandleFunc("GET /api/media", a(s.handleMediaList))
	s.mux.HandleFunc("POST /api/media", a(s.handleUpload))
	s.mux.HandleFunc("PUT /api/media/{id}", a(s.handleMediaUpdate))
	s.mux.HandleFunc("DELETE /api/media/{id}", a(s.handleMediaDelete))
	s.mux.HandleFunc("GET /api/media/{id}/audio", a(s.handleMediaAudio))

	s.mux.HandleFunc("GET /api/voicemail/{ext}", a(s.handleVMList))
	s.mux.HandleFunc("GET /api/voicemail/{ext}/{folder}/{msg}", a(s.handleVMAudio))
	s.mux.HandleFunc("DELETE /api/voicemail/{ext}/{folder}/{msg}", a(s.handleVMDelete))

	s.mux.HandleFunc("GET /api/wakeup/settings", a(s.handleWakeupGet))
	s.mux.HandleFunc("PUT /api/wakeup/settings", a(s.handleWakeupPut))
	s.mux.HandleFunc("GET /api/wakeupcalls", a(s.handleWakeupCalls))
	s.mux.HandleFunc("POST /api/wakeupcalls", a(s.handleWakeupCreate))
	s.mux.HandleFunc("POST /api/wakeupcalls/{id}/now", a(s.handleWakeupNow))
	s.mux.HandleFunc("DELETE /api/wakeupcalls/{id}", a(s.handleWakeupDelete))

	crud[store.Extension](s, "extensions", func(st *store.State) *[]store.Extension { return &st.Extensions }, crudOpts[store.Extension]{
		dirty: true,
		prepare: func(st *store.State, e *store.Extension, old *store.Extension) error {
			e.Number = strings.TrimSpace(e.Number)
			e.Name = strings.TrimSpace(e.Name)
			if len(e.Codecs) == 0 {
				e.Codecs = []string{"g722", "ulaw"}
			}
			if e.MaxContacts == 0 {
				e.MaxContacts = 1
			}
			if e.Secret == Mask || e.Secret == "" {
				if old != nil {
					e.Secret = old.Secret
				} else {
					e.Secret = store.RandomString(24)
				}
			}
			if e.Voicemail && e.VMPin == "" {
				e.VMPin = store.RandomDigits(6)
			}
			return nil
		},
		present: func(e store.Extension) store.Extension { e.Secret = Mask; return e },
		onDelete: func(st *store.State, id string) {
			for i := range st.RingGroups {
				st.RingGroups[i].Members = without(st.RingGroups[i].Members, id)
			}
			for i := range st.Phones {
				if st.Phones[i].ExtensionID == id {
					st.Phones[i].ExtensionID = ""
				}
			}
			var calls []store.WakeupCall
			for _, c := range st.WakeupCalls {
				if c.ExtensionID != id {
					calls = append(calls, c)
				}
			}
			st.WakeupCalls = calls
		},
	})
	crud[store.RingGroup](s, "ringgroups", func(st *store.State) *[]store.RingGroup { return &st.RingGroups }, crudOpts[store.RingGroup]{
		dirty: true,
		prepare: func(st *store.State, g *store.RingGroup, old *store.RingGroup) error {
			if g.RingSeconds == 0 {
				g.RingSeconds = 25
			}
			if g.Failover != nil && g.Failover.Type == "" {
				g.Failover = nil
			}
			return nil
		},
	})
	crud[store.Trunk](s, "trunks", func(st *store.State) *[]store.Trunk { return &st.Trunks }, crudOpts[store.Trunk]{
		dirty: true,
		prepare: func(st *store.State, t *store.Trunk, old *store.Trunk) error {
			if t.Secret == Mask {
				t.Secret = ""
				if old != nil {
					t.Secret = old.Secret
				}
			}
			if t.Transport == "" {
				t.Transport = "udp"
			}
			if t.Port == 0 {
				t.Port = map[string]int{"tls": 5061}[t.Transport]
				if t.Port == 0 {
					t.Port = 5060
				}
			}
			if len(t.Codecs) == 0 {
				t.Codecs = []string{"ulaw", "alaw"}
				if t.Kind == "homeassistant" {
					t.Codecs = []string{"ulaw"}
				}
			}
			if t.Kind == "telnyx" {
				if t.Host == "" {
					t.Host = "sip.telnyx.com"
				}
				if old == nil && len(t.Match) == 0 {
					t.Match = append([]string{}, telnyxMatch...)
				}
			}
			return nil
		},
		present: func(t store.Trunk) store.Trunk {
			if t.Secret != "" {
				t.Secret = Mask
			}
			return t
		},
		onDelete: func(st *store.State, id string) {
			for i := range st.OutboundRoutes {
				st.OutboundRoutes[i].Trunks = without(st.OutboundRoutes[i].Trunks, id)
			}
		},
	})
	crud[store.OutboundRoute](s, "outbound", func(st *store.State) *[]store.OutboundRoute { return &st.OutboundRoutes }, crudOpts[store.OutboundRoute]{dirty: true})
	crud[store.InboundRoute](s, "inbound", func(st *store.State) *[]store.InboundRoute { return &st.InboundRoutes }, crudOpts[store.InboundRoute]{dirty: true})
	crud[store.FeatureCode](s, "featurecodes", func(st *store.State) *[]store.FeatureCode { return &st.FeatureCodes }, crudOpts[store.FeatureCode]{
		dirty: true,
		prepare: func(st *store.State, f *store.FeatureCode, old *store.FeatureCode) error {
			f.Code = strings.TrimSpace(f.Code)
			if old != nil && old.Builtin {
				// Built-ins: only the code, name and enabled flag can change.
				f.Action, f.Dest, f.Builtin = old.Action, nil, true
				return nil
			}
			f.Builtin = false
			f.Action = "dest"
			return nil
		},
	})
	crud[store.KeyProfile](s, "keyprofiles", func(st *store.State) *[]store.KeyProfile { return &st.KeyProfiles }, crudOpts[store.KeyProfile]{
		onDelete: func(st *store.State, id string) {
			for i := range st.Phones {
				if st.Phones[i].KeyProfileID == id {
					st.Phones[i].KeyProfileID = ""
				}
			}
		},
	})
	crud[store.SettingProfile](s, "settingprofiles", func(st *store.State) *[]store.SettingProfile { return &st.SettingProfiles }, crudOpts[store.SettingProfile]{
		prepare: func(st *store.State, sp *store.SettingProfile, old *store.SettingProfile) error {
			for k, v := range sp.Settings {
				if strings.TrimSpace(v) == "" {
					delete(sp.Settings, k)
				}
			}
			if pw, ok := sp.Settings["admin_password"]; ok && pw == Mask && old != nil {
				sp.Settings["admin_password"] = old.Settings["admin_password"]
			}
			return nil
		},
		present: func(sp store.SettingProfile) store.SettingProfile {
			if _, ok := sp.Settings["admin_password"]; ok {
				cp := map[string]string{}
				for k, v := range sp.Settings {
					cp[k] = v
				}
				cp["admin_password"] = Mask
				sp.Settings = cp
			}
			return sp
		},
		onDelete: func(st *store.State, id string) {
			for i := range st.Phones {
				if st.Phones[i].SettingProfileID == id {
					st.Phones[i].SettingProfileID = ""
				}
			}
		},
	})
	crud[store.Phone](s, "phones", func(st *store.State) *[]store.Phone { return &st.Phones }, crudOpts[store.Phone]{
		prepare: func(st *store.State, p *store.Phone, old *store.Phone) error {
			p.MAC = store.NormalizeMAC(p.MAC)
			if p.MAC == "" {
				return &store.ValidationError{Msg: "enter the phone's MAC address (12 hex digits)"}
			}
			if p.Vendor == "" {
				p.Vendor = "generic"
			}
			if old != nil {
				p.LastProvisioned = old.LastProvisioned
			}
			return nil
		},
	})
	crud[store.MOHClass](s, "moh", func(st *store.State) *[]store.MOHClass { return &st.MOHClasses }, crudOpts[store.MOHClass]{
		dirty: true,
		onDelete: func(st *store.State, id string) {
			for i := range st.Extensions {
				if st.Extensions[i].MOHClass == id {
					st.Extensions[i].MOHClass = ""
				}
			}
			if st.Settings.DefaultMOH == id {
				st.Settings.DefaultMOH = ""
			}
		},
	})
	crud[store.Character](s, "characters", func(st *store.State) *[]store.Character { return &st.Wakeup.Characters }, crudOpts[store.Character]{
		onDelete: func(st *store.State, id string) {
			for i := range st.Wakeup.Menus {
				st.Wakeup.Menus[i].Options = withoutOpt(st.Wakeup.Menus[i].Options, id)
			}
			for i := range st.WakeupCalls {
				if st.WakeupCalls[i].CharacterID == id {
					st.WakeupCalls[i].CharacterID = ""
				}
			}
		},
	})
	crud[store.Menu](s, "menus", func(st *store.State) *[]store.Menu { return &st.Wakeup.Menus }, crudOpts[store.Menu]{
		onDelete: func(st *store.State, id string) {
			for i := range st.Wakeup.Menus {
				st.Wakeup.Menus[i].Options = withoutOpt(st.Wakeup.Menus[i].Options, id)
			}
			if st.Wakeup.RootMenu == id {
				st.Wakeup.RootMenu = ""
			}
		},
	})
}

func without(list []string, id string) []string {
	out := list[:0:0]
	for _, v := range list {
		if v != id {
			out = append(out, v)
		}
	}
	return out
}

func withoutOpt(list []store.MenuOption, target string) []store.MenuOption {
	var out []store.MenuOption
	for _, o := range list {
		if o.Target != target {
			out = append(out, o)
		}
	}
	return out
}

// ---------------- status / apply / settings ----------------

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	ctx, cancel := withTimeout(r, 5*time.Second)
	defer cancel()
	resp := map[string]any{"asterisk": s.PBX.AMI.Connected()}
	s.Store.Read(func(st *store.State) {
		resp["dirty"] = st.Dirty
		resp["applied_at"] = st.AppliedAt
		resp["counts"] = map[string]int{"extensions": len(st.Extensions), "phones": len(st.Phones), "trunks": len(st.Trunks),
			"media": len(st.Media), "discovered": countNew(st.Discovered)}
		var up []store.WakeupCall
		for _, c := range st.WakeupCalls {
			if c.Status == "scheduled" || c.Status == "calling" {
				up = append(up, c)
			}
		}
		sort.Slice(up, func(i, j int) bool { return up[i].At.Before(up[j].At) })
		if len(up) > 5 {
			up = up[:5]
		}
		resp["upcoming_wakeups"] = up
	})
	if s.PBX.AMI.Connected() {
		if c, err := s.PBX.Contacts(ctx); err == nil {
			resp["contacts"] = c
		}
		if reg, err := s.PBX.Registrations(ctx); err == nil {
			resp["registrations"] = reg
		}
	}
	jsonOut(w, http.StatusOK, resp)
}

func countNew(ds []store.Discovered) int {
	n := 0
	for _, d := range ds {
		if !d.Ignored {
			n++
		}
	}
	return n
}

func (s *Server) handleApply(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	res, err := s.PBX.Apply(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("configuration applied", "user", sess.Username, "changed", res.Changed)
	jsonOut(w, http.StatusOK, res)
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var st store.Settings
	s.Store.Read(func(x *store.State) { st = x.Settings })
	jsonOut(w, http.StatusOK, st)
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var in store.Settings
	if !readJSON(w, r, &in) {
		return
	}
	err := s.Store.Update(true, func(st *store.State) error { st.Settings = in; return nil })
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, in)
}

// pbxHost is the address phones should register to.
func (s *Server) pbxHost() string {
	h := s.Cfg.PBXHost
	s.Store.Read(func(st *store.State) {
		if st.Settings.PBXHost != "" {
			h = st.Settings.PBXHost
		}
	})
	return h
}

func (s *Server) handleProvInfo(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var p store.Provisioning
	s.Store.Read(func(st *store.State) { p = st.Provisioning })
	_, port, _ := strings.Cut(s.Cfg.ProvListenAddr, ":")
	host := s.pbxHost()
	if host == "" {
		host = "<pbx-ip>"
	}
	jsonOut(w, http.StatusOK, map[string]string{
		"url":      fmt.Sprintf("http://%s:%s@%s:%s/", p.Username, p.Password, host, port),
		"username": p.Username, "password": p.Password,
	})
}

func (s *Server) handleProvRotate(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	err := s.Store.Update(false, func(st *store.State) error {
		st.Provisioning.Password = store.RandomString(24)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.handleProvInfo(w, r, nil)
}

func (s *Server) handleRevealSecret(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	id := r.PathValue("id")
	var secret string
	s.Store.Read(func(st *store.State) {
		for _, e := range st.Extensions {
			if e.ID == id {
				secret = e.Secret
			}
		}
	})
	if secret == "" {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	s.Log.Info("extension secret revealed", "user", sess.Username, "extension_id", id)
	jsonOut(w, http.StatusOK, map[string]string{"secret": secret})
}

// ---------------- discovery & phones ----------------

func (s *Server) handleDiscoveryList(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var out []store.Discovered
	s.Store.Read(func(st *store.State) {
		for _, d := range st.Discovered {
			if !d.Ignored {
				out = append(out, d)
			}
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var req struct {
		CIDR string `json:"cidr"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	res, err := discovery.Scan(ctx, req.CIDR, 5060)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, x := range res {
		discovery.Record(s.Store, "scan", x.IP, x.MAC, x.UserAgent)
	}
	// Also pick up anything already registered to Asterisk.
	if s.PBX.AMI.Connected() {
		if cs, err := s.PBX.Contacts(ctx); err == nil {
			for _, c := range cs {
				if c.IP != "" {
					discovery.Record(s.Store, "registration", c.IP, discovery.LookupMAC(c.IP), c.UserAgent)
				}
			}
		}
	}
	jsonOut(w, http.StatusOK, map[string]any{"found": len(res)})
}

func (s *Server) handleAdopt(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	var req struct {
		Name             string `json:"name"`
		MAC              string `json:"mac"`
		Vendor           string `json:"vendor"`
		ExtensionID      string `json:"extension_id"` // "" none, "new" create one
		KeyProfileID     string `json:"key_profile_id"`
		SettingProfileID string `json:"setting_profile_id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var phone store.Phone
	err := s.Store.Update(true, func(st *store.State) error {
		idx := -1
		for i, d := range st.Discovered {
			if d.ID == id {
				idx = i
			}
		}
		if idx < 0 {
			return errNotFound
		}
		d := st.Discovered[idx]
		mac := d.MAC
		if mac == "" {
			mac = store.NormalizeMAC(req.MAC)
		}
		if mac == "" {
			return &store.ValidationError{Msg: "this device's MAC address is unknown; enter it (on the phone's label or status screen)"}
		}
		vendor := req.Vendor
		if vendor == "" {
			vendor = d.Vendor
		}
		extID := req.ExtensionID
		if extID == "new" {
			num := nextFreeNumber(st)
			name := req.Name
			if name == "" {
				name = safeName(vendor + " " + d.Model)
			}
			e := store.Extension{ID: store.NewID(), Number: num, Name: name, Secret: store.RandomString(24),
				Codecs: []string{"g722", "ulaw"}, MaxContacts: 1, Voicemail: true, VMPin: store.RandomDigits(6)}
			st.Extensions = append(st.Extensions, e)
			extID = e.ID
		}
		phone = store.Phone{ID: store.NewID(), Name: req.Name, MAC: mac, Vendor: vendor, Model: d.Model, IP: d.IP,
			ExtensionID: extID, KeyProfileID: req.KeyProfileID, SettingProfileID: req.SettingProfileID}
		st.Phones = append(st.Phones, phone)
		st.Discovered = append(st.Discovered[:idx], st.Discovered[idx+1:]...)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusCreated, phone)
}

// safeName reduces text to the characters allowed in names.
func safeName(n string) string {
	out := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune(" ._'&-", r) {
			return r
		}
		return -1
	}, n)
	out = strings.TrimSpace(out)
	if len(out) > 40 {
		out = out[:40]
	}
	if out == "" {
		out = "Phone"
	}
	if out[0] >= 'a' && out[0] <= 'z' {
		out = string(out[0]-32) + out[1:]
	}
	return out
}

func nextFreeNumber(st *store.State) string {
	used := map[string]bool{}
	for _, e := range st.Extensions {
		used[e.Number] = true
	}
	for _, g := range st.RingGroups {
		used[g.Number] = true
	}
	for n := 100; n < 1000; n++ {
		if !used[strconv.Itoa(n)] {
			return strconv.Itoa(n)
		}
	}
	return "9999"
}

func (s *Server) handleIgnore(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Discovered {
			if st.Discovered[i].ID == id {
				st.Discovered[i].Ignored = true
				return nil
			}
		}
		return errNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePhonesBulk(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var req struct {
		IDs              []string             `json:"ids"`
		KeyProfileID     *string              `json:"key_profile_id"`
		SettingProfileID *string              `json:"setting_profile_id"`
		Vendor           *string              `json:"vendor"`
		ClearOverrides   bool                 `json:"clear_overrides"`
		SetKeys          map[string]store.Key `json:"set_keys"` // position ("1".."64") -> key override
		Resync           bool                 `json:"resync"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 500 {
		jsonErr(w, http.StatusUnprocessableEntity, "select between 1 and 500 phones")
		return
	}
	sel := map[string]bool{}
	for _, id := range req.IDs {
		sel[id] = true
	}
	type target struct{ ext, vendor string }
	var resync []target
	err := s.Store.Update(false, func(st *store.State) error {
		exts := map[string]string{}
		for _, e := range st.Extensions {
			exts[e.ID] = e.Number
		}
		for i := range st.Phones {
			p := &st.Phones[i]
			if !sel[p.ID] {
				continue
			}
			if req.KeyProfileID != nil {
				p.KeyProfileID = *req.KeyProfileID
			}
			if req.SettingProfileID != nil {
				p.SettingProfileID = *req.SettingProfileID
			}
			if req.Vendor != nil {
				p.Vendor = *req.Vendor
			}
			if req.ClearOverrides {
				p.KeyOverrides = nil
			}
			if len(req.SetKeys) > 0 {
				// Start from the profile keys so positions line up.
				if len(p.KeyOverrides) == 0 {
					for _, kp := range st.KeyProfiles {
						if kp.ID == p.KeyProfileID {
							p.KeyOverrides = append([]store.Key{}, kp.Keys...)
						}
					}
				}
				for pos, k := range req.SetKeys {
					n, err := strconv.Atoi(pos)
					if err != nil || n < 1 || n > 64 {
						return &store.ValidationError{Msg: "key position must be 1-64"}
					}
					for len(p.KeyOverrides) < n {
						p.KeyOverrides = append(p.KeyOverrides, store.Key{Type: "none"})
					}
					p.KeyOverrides[n-1] = k
				}
			}
			if req.Resync && exts[p.ExtensionID] != "" {
				resync = append(resync, target{exts[p.ExtensionID], p.Vendor})
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	ctx, cancel := withTimeout(r, 20*time.Second)
	defer cancel()
	failed := 0
	for _, t := range resync {
		if err := s.PBX.CheckSync(ctx, t.ext, t.vendor); err != nil {
			failed++
		}
	}
	jsonOut(w, http.StatusOK, map[string]int{"updated": len(req.IDs), "resynced": len(resync) - failed, "resync_failed": failed})
}

func (s *Server) handleResync(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	var ext, vendor string
	s.Store.Read(func(st *store.State) {
		for _, p := range st.Phones {
			if p.ID == id {
				vendor = p.Vendor
				for _, e := range st.Extensions {
					if e.ID == p.ExtensionID {
						ext = e.Number
					}
				}
			}
		}
	})
	if ext == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "phone has no extension")
		return
	}
	ctx, cancel := withTimeout(r, 10*time.Second)
	defer cancel()
	if err := s.PBX.CheckSync(ctx, ext, vendor); err != nil {
		jsonErr(w, http.StatusBadGateway, "phone did not accept re-sync (is it registered?)")
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePhoneConfig(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	var body string
	found := false
	s.Store.Read(func(st *store.State) {
		for _, p := range st.Phones {
			if p.ID == id {
				found = true
				in, ok := provision.BuildInput(st, p, s.pbxHost())
				if !ok {
					body = "# This phone has no extension yet."
					return
				}
				in.Ext.Secret = "********"
				if _, ok := in.Settings["admin_password"]; ok {
					in.Settings["admin_password"] = "********"
				}
				body, _ = provision.Render(in)
			}
		}
	})
	if !found {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	jsonOut(w, http.StatusOK, map[string]string{"config": body})
}

// ---------------- media ----------------

func (s *Server) handleMediaList(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var out []store.Media
	s.Store.Read(func(st *store.State) { out = append(out, st.Media...) })
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	cat := r.URL.Query().Get("category")
	if !contains(store.MediaCats, cat) {
		jsonErr(w, http.StatusUnprocessableEntity, "category must be one of moh, prompt, wakeup, greeting")
		return
	}
	select {
	case s.uploadSem <- struct{}{}:
		defer func() { <-s.uploadSem }()
	default:
		jsonErr(w, http.StatusTooManyRequests, "another upload is being processed; try again shortly")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.Cfg.MaxUploadBytes+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "expected a multipart file upload")
		return
	}
	var created []store.Media
	for i := 0; i < 20; i++ {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		if part.FormName() != "file" || part.FileName() == "" {
			part.Close()
			continue
		}
		id := store.NewID()
		name := media.CleanName(part.FileName())
		secs, size, err := s.Media.Import(r.Context(), id, name, part)
		part.Close()
		if err != nil {
			if strings.Contains(err.Error(), "request body too large") {
				jsonErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file too large (max %d MB)", s.Cfg.MaxUploadBytes>>20))
				return
			}
			s.fail(w, err)
			return
		}
		m := store.Media{ID: id, Name: name, Category: cat, Seconds: secs, Bytes: size, CreatedAt: time.Now()}
		if err := s.Store.Update(false, func(st *store.State) error {
			st.Media = append(st.Media, m)
			return nil
		}); err != nil {
			s.Media.Remove(id)
			s.fail(w, err)
			return
		}
		created = append(created, m)
	}
	if len(created) == 0 {
		jsonErr(w, http.StatusBadRequest, "no file received")
		return
	}
	jsonOut(w, http.StatusCreated, created)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Server) handleMediaUpdate(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	var req struct {
		Name     string `json:"name"`
		Category string `json:"category"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Media {
			if st.Media[i].ID == id {
				st.Media[i].Name = media.CleanName(req.Name)
				st.Media[i].Category = req.Category
				return nil
			}
		}
		return errNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMediaDelete(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	err := s.Store.Update(true, func(st *store.State) error {
		idx := -1
		for i := range st.Media {
			if st.Media[i].ID == id {
				idx = i
			}
		}
		if idx < 0 {
			return errNotFound
		}
		st.Media = append(st.Media[:idx], st.Media[idx+1:]...)
		for i := range st.MOHClasses {
			st.MOHClasses[i].Media = without(st.MOHClasses[i].Media, id)
		}
		clear := func(p *string) {
			if *p == id {
				*p = ""
			}
		}
		pr := &st.Wakeup.Prompts
		for _, p := range []*string{&pr.EnterTime, &pr.AMPM, &pr.Repeat, &pr.Confirmed, &pr.Cancelled, &pr.Invalid, &pr.NoneSet, &pr.Goodbye, &pr.WakeMenu} {
			clear(p)
		}
		for i := range st.Wakeup.Characters {
			c := &st.Wakeup.Characters[i]
			for _, p := range []*string{&c.Intro, &c.AskTime, &c.Confirm, &c.Wake, &c.Snooze, &c.Goodbye} {
				clear(p)
			}
		}
		for i := range st.Wakeup.Menus {
			clear(&st.Wakeup.Menus[i].Greeting)
		}
		return nil
	})
	if err != nil {
		if store.IsValidation(err) {
			jsonErr(w, http.StatusUnprocessableEntity, "this file is still used: "+err.Error())
			return
		}
		s.fail(w, err)
		return
	}
	s.Media.Remove(id)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMediaAudio(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	known := false
	s.Store.Read(func(st *store.State) {
		for _, m := range st.Media {
			if m.ID == id {
				known = true
			}
		}
	})
	if !known {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	p, err := s.Media.Path8k(id)
	if err != nil {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	serveWav(w, r, p)
}

func serveWav(w http.ResponseWriter, r *http.Request, path string) {
	f, err := os.Open(path)
	if err != nil {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Disposition", "inline")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// ---------------- voicemail ----------------

var (
	reVMFolder = regexp.MustCompile(`^(INBOX|Old|Work|Family|Friends|Urgent)$`)
	reVMMsg    = regexp.MustCompile(`^msg[0-9]{4}$`)
)

type vmMessage struct {
	Folder   string    `json:"folder"`
	ID       string    `json:"id"`
	CallerID string    `json:"callerid"`
	Time     time.Time `json:"time"`
	Duration int       `json:"duration"`
}

func (s *Server) vmBox(ext string) (string, bool) {
	ok := false
	s.Store.Read(func(st *store.State) {
		for _, e := range st.Extensions {
			if e.Number == ext && e.Voicemail {
				ok = true
			}
		}
	})
	if !ok || !store.ValidExtNum(ext) {
		return "", false
	}
	return filepath.Join(s.Cfg.VoicemailDir, ext), true
}

func (s *Server) handleVMList(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	dir, ok := s.vmBox(r.PathValue("ext"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "no such mailbox")
		return
	}
	out := []vmMessage{}
	for _, folder := range []string{"INBOX", "Old", "Urgent"} {
		entries, _ := os.ReadDir(filepath.Join(dir, folder))
		for _, e := range entries {
			name := strings.TrimSuffix(e.Name(), ".txt")
			if !strings.HasSuffix(e.Name(), ".txt") || !reVMMsg.MatchString(name) {
				continue
			}
			m := vmMessage{Folder: folder, ID: name}
			if f, err := os.Open(filepath.Join(dir, folder, e.Name())); err == nil {
				sc := bufio.NewScanner(f)
				for sc.Scan() {
					k, v, _ := strings.Cut(sc.Text(), "=")
					switch k {
					case "callerid":
						m.CallerID = discovery.Clean(v)
					case "origtime":
						if n, err := strconv.ParseInt(v, 10, 64); err == nil {
							m.Time = time.Unix(n, 0)
						}
					case "duration":
						m.Duration, _ = strconv.Atoi(v)
					}
				}
				f.Close()
			}
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) vmPath(r *http.Request) (string, string, bool) {
	dir, ok := s.vmBox(r.PathValue("ext"))
	folder, msg := r.PathValue("folder"), r.PathValue("msg")
	if !ok || !reVMFolder.MatchString(folder) || !reVMMsg.MatchString(msg) {
		return "", "", false
	}
	return filepath.Join(dir, folder), msg, true
}

func (s *Server) handleVMAudio(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	dir, msg, ok := s.vmPath(r)
	if !ok {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	serveWav(w, r, filepath.Join(dir, msg+".wav"))
}

func (s *Server) handleVMDelete(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	dir, msg, ok := s.vmPath(r)
	if !ok {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	matches, _ := filepath.Glob(filepath.Join(dir, msg+".*"))
	for _, m := range matches {
		os.Remove(m)
	}
	ctx, cancel := withTimeout(r, 5*time.Second)
	defer cancel()
	s.PBX.VoicemailRefresh(ctx, r.PathValue("ext"))
	s.Log.Info("voicemail deleted", "user", sess.Username, "mailbox", r.PathValue("ext"), "msg", msg)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------- wake-up ----------------

type wakeupSettings struct {
	Enabled       bool          `json:"enabled"`
	SnoozeMinutes int           `json:"snooze_minutes"`
	MaxAttempts   int           `json:"max_attempts"`
	RetryMinutes  int           `json:"retry_minutes"`
	RingSeconds   int           `json:"ring_seconds"`
	CallerIDName  string        `json:"caller_id_name"`
	RootMenu      string        `json:"root_menu"`
	Prompts       store.Prompts `json:"prompts"`
}

func (s *Server) handleWakeupGet(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var out wakeupSettings
	s.Store.Read(func(st *store.State) {
		x := st.Wakeup
		out = wakeupSettings{x.Enabled, x.SnoozeMinutes, x.MaxAttempts, x.RetryMinutes, x.RingSeconds, x.CallerIDName, x.RootMenu, x.Prompts}
	})
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleWakeupPut(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var in wakeupSettings
	if !readJSON(w, r, &in) {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		x := &st.Wakeup
		x.Enabled, x.SnoozeMinutes, x.MaxAttempts, x.RetryMinutes = in.Enabled, in.SnoozeMinutes, in.MaxAttempts, in.RetryMinutes
		x.RingSeconds, x.CallerIDName, x.RootMenu, x.Prompts = in.RingSeconds, in.CallerIDName, in.RootMenu, in.Prompts
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, in)
}

func (s *Server) handleWakeupCalls(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var out []store.WakeupCall
	s.Store.Read(func(st *store.State) { out = append(out, st.WakeupCalls...) })
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	jsonOut(w, http.StatusOK, out)
}

var reHHMM = regexp.MustCompile(`^([01]?[0-9]|2[0-3]):([0-5][0-9])$`)

func (s *Server) handleWakeupCreate(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var req struct {
		ExtensionID string `json:"extension_id"`
		CharacterID string `json:"character_id"`
		Time        string `json:"time"`
		Repeat      string `json:"repeat"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	m := reHHMM.FindStringSubmatch(req.Time)
	if m == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "time must be HH:MM (24-hour)")
		return
	}
	hh, _ := strconv.Atoi(m[1])
	mm, _ := strconv.Atoi(m[2])
	if req.Repeat == "" {
		req.Repeat = "once"
	}
	c, err := s.Wakeup.Schedule(req.ExtensionID, req.CharacterID, hh, mm, req.Repeat, "web")
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusCreated, c)
}

func (s *Server) handleWakeupNow(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			if st.WakeupCalls[i].ID == id {
				st.WakeupCalls[i].At = time.Now()
				st.WakeupCalls[i].Status = "scheduled"
				st.WakeupCalls[i].Attempts = 0
				return nil
			}
		}
		return errNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWakeupDelete(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			if st.WakeupCalls[i].ID == id {
				st.WakeupCalls = append(st.WakeupCalls[:i], st.WakeupCalls[i+1:]...)
				return nil
			}
		}
		return errNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}
