// Package wakeup runs the wake-up call service: the phone IVR (FastAGI),
// the scheduler that places the calls, and optional Home Assistant events.
package wakeup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/gorick1/sipdeck/internal/agi"
	"github.com/gorick1/sipdeck/internal/pbx"
	"github.com/gorick1/sipdeck/internal/store"
)

type Service struct {
	Store     *store.Store
	PBX       *pbx.PBX
	SoundsDir string
	TZ        *time.Location
	Log       *slog.Logger

	mu       sync.Mutex
	inflight map[string]time.Time // call id -> give-up deadline
	answered map[string]bool
	http     *http.Client
}

func New(st *store.Store, p *pbx.PBX, soundsDir string, tz *time.Location, log *slog.Logger) *Service {
	return &Service{Store: st, PBX: p, SoundsDir: soundsDir, TZ: tz, Log: log,
		inflight: map[string]time.Time{}, answered: map[string]bool{},
		http: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}}
}

// Built-in fallbacks (Asterisk core sounds) when no recording is uploaded.
const (
	sndBeep      = "beep"
	sndInvalid   = "pbx-invalid"
	sndTryAgain  = "please-try-again"
	sndThanks    = "auth-thankyou"
	sndGoodbye   = "goodbye"
	sndCancelled = "cancelled"
	sndTimeIs    = "at-tone-time-exactly"
	sndYouHave   = "vm-youhave"
)

func (s *Service) file(mediaID, fallback string) string {
	if mediaID != "" && store.ValidID(mediaID) {
		return filepath.Join(s.SoundsDir, mediaID)
	}
	return fallback
}

// ---------------- scheduling helpers ----------------

// NextAt returns the next time hh:mm occurs after now, honouring repeat.
func NextAt(now time.Time, hh, mm int, repeat string, tz *time.Location) time.Time {
	now = now.In(tz)
	t := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, tz)
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	if repeat == "weekdays" {
		for t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
			t = t.AddDate(0, 0, 1)
		}
	}
	return t
}

// Schedule adds a wake-up call.
func (s *Service) Schedule(extID, charID string, hh, mm int, repeat, source string) (*store.WakeupCall, error) {
	if hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return nil, &store.ValidationError{Msg: "time must be HH:MM"}
	}
	c := store.WakeupCall{ID: store.NewID(), ExtensionID: extID, CharacterID: charID, Repeat: repeat,
		Time: time.Date(2000, 1, 1, hh, mm, 0, 0, time.UTC).Format("15:04"),
		At:   NextAt(time.Now(), hh, mm, repeat, s.TZ), Status: "scheduled", Source: source, CreatedAt: time.Now()}
	err := s.Store.Update(false, func(st *store.State) error {
		n := 0
		for _, w := range st.WakeupCalls {
			if w.ExtensionID == extID && w.Status == "scheduled" {
				n++
			}
		}
		if n >= 10 {
			return &store.ValidationError{Msg: "too many wake-up calls for this extension"}
		}
		st.WakeupCalls = append(st.WakeupCalls, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.notify("wakeup_scheduled", c)
	return &c, nil
}

// Run is the scheduler loop.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

func (s *Service) tick(ctx context.Context) {
	now := time.Now()
	var w store.Wakeup
	var due []store.WakeupCall
	exts := map[string]string{}
	s.Store.Read(func(st *store.State) {
		w = st.Wakeup
		for _, e := range st.Extensions {
			exts[e.ID] = e.Number
		}
		for _, c := range st.WakeupCalls {
			if c.Status == "scheduled" && !c.At.After(now) {
				due = append(due, c)
			}
		}
	})

	// Calls that rang out without being answered.
	s.mu.Lock()
	var expired []string
	for id, deadline := range s.inflight {
		if now.After(deadline) {
			if !s.answered[id] {
				expired = append(expired, id)
			}
			delete(s.inflight, id)
			delete(s.answered, id)
		}
	}
	s.mu.Unlock()
	for _, id := range expired {
		s.unanswered(id, w)
	}

	if !w.Enabled || !s.PBX.AMI.Connected() {
		return
	}
	for _, c := range due {
		num := exts[c.ExtensionID]
		if num == "" {
			continue
		}
		// Skip calls that are hours late (e.g. PBX was down): roll forward instead.
		if now.Sub(c.At) > 2*time.Hour {
			s.finish(c.ID, "missed", "PBX was offline at the scheduled time")
			continue
		}
		err := s.Store.Update(false, func(st *store.State) error {
			for i := range st.WakeupCalls {
				if st.WakeupCalls[i].ID == c.ID {
					st.WakeupCalls[i].Status = "calling"
					st.WakeupCalls[i].Attempts++
				}
			}
			return nil
		})
		if err != nil {
			s.Log.Error("wakeup update", "err", err)
			continue
		}
		s.mu.Lock()
		s.inflight[c.ID] = now.Add(time.Duration(w.RingSeconds+20) * time.Second)
		s.mu.Unlock()
		if err := s.PBX.OriginateAGI(ctx, num, "deliver,"+c.ID, w.CallerIDName, w.RingSeconds); err != nil {
			s.Log.Warn("wakeup originate failed", "ext", num, "err", err)
		}
	}
}

func (s *Service) unanswered(id string, w store.Wakeup) {
	var call store.WakeupCall
	retry := false
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			c := &st.WakeupCalls[i]
			if c.ID != id || c.Status != "calling" {
				continue
			}
			if c.Attempts < w.MaxAttempts {
				c.Status = "scheduled"
				c.At = time.Now().Add(time.Duration(w.RetryMinutes) * time.Minute)
				c.LastResult = "no answer, retrying"
				retry = true
			}
			call = *c
		}
		return nil
	})
	if !retry && call.ID != "" {
		s.finish(id, "missed", "no answer after "+strconv.Itoa(call.Attempts)+" attempts")
	}
}

// finish marks a call done/missed, or rolls a repeating call forward.
func (s *Service) finish(id, status, result string) {
	var call store.WakeupCall
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			c := &st.WakeupCalls[i]
			if c.ID != id {
				continue
			}
			c.LastResult = result
			c.Attempts = 0
			c.Snoozes = 0
			if c.Repeat != "once" {
				hh, mm, _ := parseHHMM(c.Time[:2] + c.Time[3:])
				c.At = NextAt(time.Now(), hh, mm, c.Repeat, s.TZ)
				c.Status = "scheduled"
			} else {
				c.Status = status
			}
			call = *c
		}
		// Keep history bounded.
		var keep []store.WakeupCall
		old := time.Now().Add(-14 * 24 * time.Hour)
		for _, c := range st.WakeupCalls {
			if (c.Status == "done" || c.Status == "missed" || c.Status == "cancelled") && c.At.Before(old) {
				continue
			}
			keep = append(keep, c)
		}
		st.WakeupCalls = keep
		return nil
	})
	if call.ID != "" {
		s.notify("wakeup_"+status, call)
	}
}

// notify posts an event to the Home Assistant webhook, if configured.
func (s *Service) notify(event string, c store.WakeupCall) {
	var url, ext, char string
	s.Store.Read(func(st *store.State) {
		url = st.Settings.HAWebhookURL
		for _, e := range st.Extensions {
			if e.ID == c.ExtensionID {
				ext = e.Number
			}
		}
		for _, ch := range st.Wakeup.Characters {
			if ch.ID == c.CharacterID {
				char = ch.Name
			}
		}
	})
	if url == "" {
		return
	}
	body, _ := json.Marshal(map[string]any{"event": event, "extension": ext, "character": char,
		"time": c.At.In(s.TZ).Format(time.RFC3339), "repeat": c.Repeat})
	go func() {
		resp, err := s.http.Post(url, "application/json", bytes.NewReader(body))
		if err != nil {
			s.Log.Warn("home assistant webhook failed", "err", err)
			return
		}
		resp.Body.Close()
	}()
}

// ---------------- AGI ----------------

// Handle dispatches AGI requests.
func (s *Service) Handle(ctx context.Context, a *agi.Session) error {
	switch a.Path {
	case "wakeup":
		if len(a.Args) < 1 || !store.ValidExtNum(a.Args[0]) {
			return errors.New("wakeup: bad extension argument")
		}
		return s.phoneMenu(ctx, a, a.Args[0])
	case "deliver":
		if len(a.Args) < 1 || !store.ValidID(a.Args[0]) {
			return errors.New("deliver: bad call id")
		}
		return s.deliver(ctx, a, a.Args[0])
	}
	return errors.New("unknown AGI path")
}

func (s *Service) phoneMenu(ctx context.Context, a *agi.Session, extNum string) error {
	var w store.Wakeup
	var extID string
	s.Store.Read(func(st *store.State) {
		w = st.Wakeup
		for _, e := range st.Extensions {
			if e.Number == extNum {
				extID = e.ID
			}
		}
	})
	if extID == "" || !w.Enabled {
		a.Stream(sndInvalid, "")
		return nil
	}
	if err := a.Answer(); err != nil {
		return err
	}
	menus := map[string]store.Menu{}
	for _, m := range w.Menus {
		menus[m.ID] = m
	}
	chars := map[string]store.Character{}
	for _, c := range w.Characters {
		chars[c.ID] = c
	}

	// No menu configured: schedule straight away with the first character.
	if w.RootMenu == "" {
		var ch store.Character
		if len(w.Characters) > 0 {
			ch = w.Characters[0]
		}
		return s.scheduleFlow(a, w, extID, ch)
	}

	menu := menus[w.RootMenu]
	for steps := 0; steps < 20 && ctx.Err() == nil; steps++ {
		var opt *store.MenuOption
		for try := 0; try < 3 && opt == nil; try++ {
			d, err := a.GetData(s.file(menu.Greeting, sndBeep), 6*time.Second, 1)
			if err != nil {
				return err
			}
			for i := range menu.Options {
				if menu.Options[i].Digit == d {
					opt = &menu.Options[i]
				}
			}
			if opt == nil {
				if _, err := a.Stream(s.file(w.Prompts.Invalid, sndInvalid), ""); err != nil {
					return err
				}
			}
		}
		if opt == nil {
			a.Stream(s.file(w.Prompts.Goodbye, sndGoodbye), "")
			return nil
		}
		switch opt.Action {
		case "character":
			ch := chars[opt.Target]
			if ch.Intro != "" {
				if _, err := a.Stream(s.file(ch.Intro, ""), ""); err != nil {
					return err
				}
			}
			return s.scheduleFlow(a, w, extID, ch)
		case "menu":
			menu = menus[opt.Target]
		case "review":
			if err := s.review(a, w, extID); err != nil {
				return err
			}
		case "cancel_all":
			s.cancelAll(extID)
			if _, err := a.Stream(s.file(w.Prompts.Cancelled, sndCancelled), ""); err != nil {
				return err
			}
		case "hangup":
			a.Stream(s.file(w.Prompts.Goodbye, sndGoodbye), "")
			return nil
		}
	}
	return nil
}

func (s *Service) scheduleFlow(a *agi.Session, w store.Wakeup, extID string, ch store.Character) error {
	ask := ch.AskTime
	if ask == "" {
		ask = w.Prompts.EnterTime
	}
	var hh, mm int
	ok := false
	for try := 0; try < 3 && !ok; try++ {
		d, err := a.GetData(s.file(ask, sndBeep), 8*time.Second, 4)
		if err != nil {
			return err
		}
		hh, mm, ok = parseHHMM(d)
		if !ok {
			if _, err := a.Stream(s.file(w.Prompts.Invalid, sndTryAgain), ""); err != nil {
				return err
			}
		}
	}
	if !ok {
		a.Stream(s.file(w.Prompts.Goodbye, sndGoodbye), "")
		return nil
	}
	// AM/PM question only when a prompt for it exists; otherwise 24-hour.
	if w.Prompts.AMPM != "" && hh >= 1 && hh <= 12 {
		d, err := a.GetData(s.file(w.Prompts.AMPM, ""), 6*time.Second, 1)
		if err != nil {
			return err
		}
		switch {
		case d == "1" && hh == 12:
			hh = 0
		case d == "2" && hh != 12:
			hh += 12
		}
	}
	repeat := "once"
	if w.Prompts.Repeat != "" {
		d, err := a.GetData(s.file(w.Prompts.Repeat, ""), 6*time.Second, 1)
		if err != nil {
			return err
		}
		switch d {
		case "2":
			repeat = "daily"
		case "3":
			repeat = "weekdays"
		}
	}
	call, err := s.Schedule(extID, ch.ID, hh, mm, repeat, "phone")
	if err != nil {
		a.Stream(s.file(w.Prompts.Invalid, sndInvalid), "")
		return nil
	}
	conf := ch.Confirm
	if conf == "" {
		conf = w.Prompts.Confirmed
	}
	if _, err := a.Stream(s.file(conf, sndThanks), ""); err != nil {
		return err
	}
	if err := a.SayTime(call.At, s.TZ.String()); err != nil {
		return err
	}
	g := ch.Goodbye
	if g == "" {
		g = w.Prompts.Goodbye
	}
	a.Stream(s.file(g, sndGoodbye), "")
	return nil
}

func parseHHMM(d string) (int, int, bool) {
	if len(d) == 3 {
		d = "0" + d
	}
	if len(d) != 4 {
		return 0, 0, false
	}
	hh, err1 := strconv.Atoi(d[:2])
	mm, err2 := strconv.Atoi(d[2:])
	if err1 != nil || err2 != nil || hh > 23 || mm > 59 {
		return 0, 0, false
	}
	return hh, mm, true
}

func (s *Service) review(a *agi.Session, w store.Wakeup, extID string) error {
	var calls []store.WakeupCall
	s.Store.Read(func(st *store.State) {
		for _, c := range st.WakeupCalls {
			if c.ExtensionID == extID && c.Status == "scheduled" {
				calls = append(calls, c)
			}
		}
	})
	if len(calls) == 0 {
		_, err := a.Stream(s.file(w.Prompts.NoneSet, sndCancelled), "")
		return err
	}
	if _, err := a.Stream(sndYouHave, ""); err != nil {
		return err
	}
	if err := a.SayNumber(len(calls)); err != nil {
		return err
	}
	for _, c := range calls {
		if err := a.SayTime(c.At, s.TZ.String()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) cancelAll(extID string) {
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			if st.WakeupCalls[i].ExtensionID == extID && st.WakeupCalls[i].Status == "scheduled" {
				st.WakeupCalls[i].Status = "cancelled"
				st.WakeupCalls[i].LastResult = "cancelled by phone"
			}
		}
		return nil
	})
}

// deliver runs when the wake-up call is answered.
func (s *Service) deliver(ctx context.Context, a *agi.Session, id string) error {
	var call store.WakeupCall
	var w store.Wakeup
	var ch store.Character
	s.Store.Read(func(st *store.State) {
		w = st.Wakeup
		for _, c := range st.WakeupCalls {
			if c.ID == id {
				call = c
			}
		}
		for _, c := range w.Characters {
			if c.ID == call.CharacterID {
				ch = c
			}
		}
	})
	if call.ID == "" || call.Status != "calling" {
		return errors.New("deliver: call not in progress")
	}
	s.mu.Lock()
	s.answered[id] = true
	s.mu.Unlock()
	if err := a.Answer(); err != nil {
		return err
	}
	for loop := 0; loop < 3 && ctx.Err() == nil; loop++ {
		if ch.Wake != "" {
			if _, err := a.Stream(s.file(ch.Wake, ""), "12"); err != nil {
				return s.snoozeOnHangup(id, w, err)
			}
		} else {
			if _, err := a.Stream(sndTimeIs, ""); err != nil {
				return s.snoozeOnHangup(id, w, err)
			}
			if err := a.SayTime(time.Now(), s.TZ.String()); err != nil {
				return s.snoozeOnHangup(id, w, err)
			}
		}
		d, err := a.GetData(s.file(w.Prompts.WakeMenu, sndBeep), 8*time.Second, 1)
		if err != nil {
			return s.snoozeOnHangup(id, w, err)
		}
		switch d {
		case "1":
			s.finish(id, "done", "answered")
			g := ch.Goodbye
			if g == "" {
				g = w.Prompts.Goodbye
			}
			a.Stream(s.file(g, sndGoodbye), "")
			return nil
		case "2":
			s.snooze(id, w)
			a.Stream(s.file(ch.Snooze, sndThanks), "")
			return nil
		}
	}
	s.snooze(id, w)
	return nil
}

// snoozeOnHangup: hanging up during the wake message counts as a snooze,
// so a half-asleep caller still gets called again.
func (s *Service) snoozeOnHangup(id string, w store.Wakeup, err error) error {
	s.snooze(id, w)
	return err
}

const maxSnoozes = 6

func (s *Service) snooze(id string, w store.Wakeup) {
	tooMany := false
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			c := &st.WakeupCalls[i]
			if c.ID == id && c.Status == "calling" {
				if c.Snoozes >= maxSnoozes {
					tooMany = true
					return nil
				}
				c.Snoozes++
				c.Status = "scheduled"
				c.Attempts = 0
				c.At = time.Now().Add(time.Duration(w.SnoozeMinutes) * time.Minute)
				c.LastResult = "snoozed"
			}
		}
		return nil
	})
	if tooMany {
		s.finish(id, "done", "snooze limit reached")
	}
}
