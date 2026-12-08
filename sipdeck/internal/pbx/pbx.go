// Package pbx ties the store, the config generator and AMI together:
// Apply writes the generated files and reloads only what changed.
package pbx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/sipdeck/internal/ami"
	"github.com/gorick1/sipdeck/internal/gen"
	"github.com/gorick1/sipdeck/internal/media"
	"github.com/gorick1/sipdeck/internal/store"
)

type PBX struct {
	Store       *store.Store
	AMI         *ami.Client
	Media       *media.Converter
	AsteriskDir string
	Paths       gen.Paths
	mu          sync.Mutex // one apply at a time
}

type ApplyResult struct {
	Changed  []string `json:"changed"`
	Reloaded []string `json:"reloaded"`
	Warning  string   `json:"warning,omitempty"`
}

func (p *PBX) Apply(ctx context.Context) (*ApplyResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.Store.Snapshot()
	files, err := gen.Render(st, p.Paths)
	if err != nil {
		return nil, err
	}
	if err := p.Media.SyncMOH(st.MOHClasses); err != nil {
		return nil, fmt.Errorf("hold music folders: %w", err)
	}
	res := &ApplyResult{}
	for _, f := range gen.Owned {
		content := []byte(files[f.Name])
		path := filepath.Join(p.AsteriskDir, f.Name)
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, content) {
			continue
		}
		if err := store.WriteFileAtomic(path, content, 0o640); err != nil {
			return nil, fmt.Errorf("write %s: %w", f.Name, err)
		}
		res.Changed = append(res.Changed, f.Name)
	}
	if p.AMI.Connected() {
		for _, f := range gen.Owned {
			for _, c := range res.Changed {
				if c == f.Name {
					if _, err := p.AMI.Command(ctx, f.Reload); err != nil {
						res.Warning = "reload failed: " + err.Error()
					} else {
						res.Reloaded = append(res.Reloaded, f.Reload)
					}
				}
			}
		}
	} else if len(res.Changed) > 0 {
		res.Warning = "Asterisk is not connected; files were written and will load when it starts"
	}
	now := time.Now()
	err = p.Store.Update(false, func(s *store.State) error {
		s.Dirty = false
		s.AppliedAt = &now
		return nil
	})
	return res, err
}

// Contact is a registered device as Asterisk sees it.
type Contact struct {
	Endpoint  string `json:"endpoint"`
	URI       string `json:"uri"`
	Status    string `json:"status"`
	RTT       string `json:"rtt_ms"`
	UserAgent string `json:"user_agent"`
	IP        string `json:"ip"`
}

func (p *PBX) Contacts(ctx context.Context) ([]Contact, error) {
	evs, err := p.AMI.List(ctx, "PJSIPShowContacts", nil)
	if err != nil {
		return nil, err
	}
	var out []Contact
	for _, e := range evs {
		if e["Event"] != "ContactList" {
			continue
		}
		c := Contact{Endpoint: e["Endpoint"], URI: e["Uri"], Status: e["Status"], UserAgent: e["UserAgent"], IP: e["ViaAddress"]}
		if rtt := e["RoundtripUsec"]; rtt != "" && rtt != "N/A" && len(rtt) > 3 {
			c.RTT = rtt[:len(rtt)-3]
		}
		if c.IP == "" {
			c.IP = hostFromURI(c.URI)
		} else if i := strings.LastIndex(c.IP, ":"); i > 0 && !strings.Contains(c.IP[:i], ":") {
			c.IP = c.IP[:i]
		}
		out = append(out, c)
	}
	return out, nil
}

// Registrations lists outbound trunk registrations.
func (p *PBX) Registrations(ctx context.Context) (map[string]string, error) {
	evs, err := p.AMI.List(ctx, "PJSIPShowRegistrationsOutbound", nil)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range evs {
		if e["Event"] == "OutboundRegistrationDetail" {
			out[strings.TrimSuffix(e["ObjectName"], "-reg")] = e["Status"]
		}
	}
	return out, nil
}

func hostFromURI(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "sips:"), "sip:")
	if i := strings.Index(u, "@"); i >= 0 {
		u = u[i+1:]
	}
	if i := strings.IndexAny(u, ";>"); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndex(u, ":"); i >= 0 && !strings.Contains(u[:i], ":") {
		u = u[:i]
	}
	return u
}

// CheckSync asks a phone registered on extension number to re-fetch its config.
func (p *PBX) CheckSync(ctx context.Context, extNumber, vendor string) error {
	if !store.ValidExtNum(extNumber) {
		return errors.New("bad extension")
	}
	event := "check-sync"
	if vendor == "yealink" {
		event = "check-sync;reboot=true"
	}
	m, err := p.AMI.Action(ctx, "PJSIPNotify", ami.Message{"Endpoint": extNumber, "Variable": "Event=" + event})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("notify failed: %s", m["Message"])
	}
	return nil
}

// Originate places a call to extension number and connects it to the AGI
// script at agiPath (e.g. "deliver,<id>").
func (p *PBX) OriginateAGI(ctx context.Context, extNumber, agiArgs, callerName string, ringSeconds int) error {
	if !store.ValidExtNum(extNumber) {
		return errors.New("bad extension")
	}
	m, err := p.AMI.Action(ctx, "Originate", ami.Message{
		"Channel":     "PJSIP/" + extNumber,
		"Application": "AGI",
		"Data":        "agi://" + p.Paths.AGIAddr + "/" + agiArgs,
		"Timeout":     fmt.Sprint(ringSeconds * 1000),
		"CallerID":    fmt.Sprintf("%q <*62>", callerName),
		"Async":       "true",
	})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("originate failed: %s", m["Message"])
	}
	return nil
}

func (p *PBX) VoicemailRefresh(ctx context.Context, mailbox string) {
	if !store.ValidExtNum(mailbox) || !p.AMI.Connected() {
		return
	}
	p.AMI.Action(ctx, "VoicemailRefresh", ami.Message{"Context": "sipdeck", "Mailbox": mailbox})
}
