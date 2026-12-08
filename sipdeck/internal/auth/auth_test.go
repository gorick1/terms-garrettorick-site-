package auth

import (
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("unexpected hash format %q", h)
	}
	if !VerifyPassword(h, "correct horse battery") {
		t.Fatal("valid password rejected")
	}
	if VerifyPassword(h, "correct horse batterY") || VerifyPassword("", "x") || VerifyPassword("$argon2id$garbage", "x") {
		t.Fatal("invalid password accepted")
	}
	// Absurd cost parameters in a tampered hash must be refused, not computed.
	if VerifyPassword("$argon2id$v=19$m=99999999,t=3,p=2$c2FsdA$aGFzaA", "x") {
		t.Fatal("accepted oversized params")
	}
}

func TestPolicy(t *testing.T) {
	for _, bad := range []string{"short", "MyPassword123", "administrator"} {
		if CheckPasswordPolicy(bad, "administrator") == nil {
			t.Errorf("policy accepted %q", bad)
		}
	}
	if err := CheckPasswordPolicy("tangerine-kettle-41", "admin"); err != nil {
		t.Error(err)
	}
}

func TestSessions(t *testing.T) {
	s := &Sessions{m: map[string]*Session{}}
	tok, sess := s.Create("u1", "admin")
	if got := s.Get(tok); got == nil || got.CSRF != sess.CSRF {
		t.Fatal("session lookup failed")
	}
	for k := range s.m {
		if k == tok {
			t.Fatal("raw token stored server-side")
		}
	}
	if s.Get(tok+"x") != nil || s.Get("") != nil {
		t.Fatal("bad token accepted")
	}
	s.DeleteUser("u1")
	if s.Get(tok) != nil {
		t.Fatal("session survived revocation")
	}
}

func TestLimiter(t *testing.T) {
	l := &Limiter{m: map[string]*attempts{}}
	for i := 0; i < freeAttempts-1; i++ {
		l.Fail("ip:1")
	}
	if ok, _ := l.Allowed("ip:1"); !ok {
		t.Fatal("locked too early")
	}
	l.Fail("ip:1")
	if ok, wait := l.Allowed("ip:1"); ok || wait <= 0 {
		t.Fatal("not locked after repeated failures")
	}
	l.Success("ip:1")
	if ok, _ := l.Allowed("ip:1"); !ok {
		t.Fatal("success did not reset")
	}
}
