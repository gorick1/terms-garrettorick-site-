// Package store keeps SipDeck's state in one JSON file. All mutations go
// through Update, which works on a deep copy, validates the result and
// writes it atomically before publishing it, so a failed or invalid change
// can never leave a half-written state on disk or in memory.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
)

type Store struct {
	path string
	mu   sync.RWMutex
	st   *State
	// OnChange is called (outside the lock) after every successful update.
	OnChange func()
}

const stateVersion = 1

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "state.json")}
	b, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.st = Defaults()
		if err := s.write(s.st); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		st := &State{}
		if err := json.Unmarshal(b, st); err != nil {
			return nil, fmt.Errorf("state.json is corrupt: %w", err)
		}
		fillDefaults(st)
		if err := st.Validate(); err != nil {
			return nil, fmt.Errorf("state.json failed validation: %w", err)
		}
		s.st = st
	}
	return s, nil
}

// Read gives fn a read-only view of the state. fn must not retain or modify it.
func (s *Store) Read(fn func(*State)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(s.st)
}

// Snapshot returns a deep copy of the state.
func (s *Store) Snapshot() *State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return clone(s.st)
}

// Update applies fn to a copy of the state; if fn and validation succeed,
// the copy is persisted and becomes current. markDirty flags that the
// Asterisk configuration needs regenerating.
func (s *Store) Update(markDirty bool, fn func(*State) error) error {
	s.mu.Lock()
	next := clone(s.st)
	if err := fn(next); err != nil {
		s.mu.Unlock()
		return err
	}
	if markDirty {
		next.Dirty = true
	}
	if err := next.Validate(); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := s.write(next); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("save state: %w", err)
	}
	s.st = next
	cb := s.OnChange
	s.mu.Unlock()
	if cb != nil {
		cb()
	}
	return nil
}

func (s *Store) write(st *State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.path, b, 0o600)
}

// WriteFileAtomic writes to a temp file in the same directory, fsyncs it
// and renames it over the destination.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after successful rename
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

func clone(st *State) *State {
	b, err := json.Marshal(st)
	if err != nil {
		panic(err) // State only contains JSON-safe types
	}
	out := &State{}
	if err := json.Unmarshal(b, out); err != nil {
		panic(err)
	}
	return out
}

// NewID returns 16 lowercase hex characters from crypto/rand.
func NewID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

const secretAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// RandomString returns n characters from an unambiguous alphanumeric alphabet.
func RandomString(n int) string { return randomFrom(secretAlphabet, n) }

// RandomDigits returns n random decimal digits.
func RandomDigits(n int) string { return randomFrom("0123456789", n) }

func randomFrom(alpha string, n int) string {
	out := make([]byte, n)
	max := big.NewInt(int64(len(alpha)))
	for i := range out {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err)
		}
		out[i] = alpha[v.Int64()]
	}
	return string(out)
}

func Defaults() *State {
	st := &State{Version: stateVersion}
	fillDefaults(st)
	st.Provisioning = Provisioning{Username: "prov" + toLowerDigits(RandomString(8)), Password: RandomString(24)}
	codes := []FeatureCode{
		{Code: "*97", Name: "My voicemail", Action: "vm_own"},
		{Code: "*98", Name: "Any voicemail", Action: "vm_any"},
		{Code: "*62", Name: "Wake-up calls", Action: "wakeup"},
		{Code: "*43", Name: "Echo test", Action: "echo"},
		{Code: "*8", Name: "Call pickup", Action: "pickup"},
		{Code: "*76", Name: "Toggle do not disturb", Action: "dnd"},
	}
	for i := range codes {
		codes[i].ID = NewID()
		codes[i].Enabled = true
		codes[i].Builtin = true
	}
	st.FeatureCodes = codes
	return st
}

func toLowerDigits(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// fillDefaults sets sane values for zero fields (also used after upgrades).
func fillDefaults(st *State) {
	if st.Version == 0 {
		st.Version = stateVersion
	}
	s := &st.Settings
	if s.SIPPort == 0 {
		s.SIPPort = 5060
	}
	if s.RingSeconds == 0 {
		s.RingSeconds = 25
	}
	if s.Language == "" {
		s.Language = "en"
	}
	if s.VMMaxMessages == 0 {
		s.VMMaxMessages = 100
	}
	if s.VMMaxSeconds == 0 {
		s.VMMaxSeconds = 180
	}
	if s.LocalNets == nil {
		s.LocalNets = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}
	}
	w := &st.Wakeup
	if w.SnoozeMinutes == 0 {
		w.SnoozeMinutes = 9
	}
	if w.MaxAttempts == 0 {
		w.MaxAttempts = 3
	}
	if w.RetryMinutes == 0 {
		w.RetryMinutes = 3
	}
	if w.RingSeconds == 0 {
		w.RingSeconds = 45
	}
	if w.CallerIDName == "" {
		w.CallerIDName = "Wake-up Call"
	}
}
