// Package agi is a minimal FastAGI server. It only listens on loopback
// (enforced by config) and every command argument is validated so a value
// can never break out into another AGI command.
package agi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Session struct {
	Env  map[string]string
	Path string   // request path, e.g. "wakeup"
	Args []string // agi_arg_1..n
	conn net.Conn
	r    *bufio.Reader
}

type Handler func(ctx context.Context, s *Session) error

var ErrHangup = errors.New("channel hung up")

// Serve accepts connections until ctx is done. Concurrency is bounded.
func Serve(ctx context.Context, addr string, log *slog.Logger, h Handler) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); ln.Close() }()
	sem := make(chan struct{}, 32)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if ra, ok := c.RemoteAddr().(*net.TCPAddr); !ok || !ra.IP.IsLoopback() {
			c.Close()
			continue
		}
		select {
		case sem <- struct{}{}:
		default:
			c.Close()
			continue
		}
		go func() {
			defer func() { <-sem }()
			defer c.Close()
			defer func() {
				if r := recover(); r != nil {
					log.Error("agi handler panic", "err", r)
				}
			}()
			s, err := newSession(c)
			if err != nil {
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
			defer cancel()
			if err := h(cctx, s); err != nil && !errors.Is(err, ErrHangup) {
				log.Warn("agi session", "path", s.Path, "err", err)
			}
		}()
	}
}

func newSession(c net.Conn) (*Session, error) {
	c.SetDeadline(time.Now().Add(10 * time.Second))
	s := &Session{Env: map[string]string{}, conn: c, r: bufio.NewReaderSize(c, 8192)}
	for i := 0; i < 200; i++ {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ": ")
		if ok {
			s.Env[k] = v
		}
	}
	req := s.Env["agi_network_script"]
	if i := strings.IndexByte(req, '?'); i >= 0 {
		req = req[:i]
	}
	s.Path = strings.Trim(req, "/")
	for i := 1; i <= 8; i++ {
		v, ok := s.Env["agi_arg_"+strconv.Itoa(i)]
		if !ok {
			break
		}
		s.Args = append(s.Args, v)
	}
	return s, nil
}

var reResult = regexp.MustCompile(`^200 result=(\S*)(?: \((.*)\))?`)

// cmd sends one AGI command and returns the numeric result and extra data.
func (s *Session) cmd(timeout time.Duration, parts ...string) (int, string, error) {
	raw, extra, err := s.rawCmd(timeout, parts...)
	if err != nil {
		return 0, "", err
	}
	n, _ := strconv.Atoi(raw)
	return n, extra, nil
}

// rawCmd returns the result= value as a string (GET DATA returns digits there).
func (s *Session) rawCmd(timeout time.Duration, parts ...string) (string, string, error) {
	for _, p := range parts {
		if strings.ContainsAny(p, "\r\n\x00") {
			return "", "", errors.New("invalid AGI argument")
		}
	}
	s.conn.SetDeadline(time.Now().Add(timeout))
	if _, err := s.conn.Write([]byte(strings.Join(parts, " ") + "\n")); err != nil {
		return "", "", ErrHangup
	}
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			return "", "", ErrHangup
		}
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "HANGUP") {
			continue // async hangup notice; the next result tells us
		}
		if strings.HasPrefix(line, "511") {
			return "", "", ErrHangup
		}
		m := reResult.FindStringSubmatch(line)
		if m == nil {
			return "", "", fmt.Errorf("agi: %.80s", line)
		}
		if m[1] == "-1" {
			return m[1], m[2], ErrHangup
		}
		return m[1], m[2], nil
	}
}

var (
	reFile   = regexp.MustCompile(`^[A-Za-z0-9/_.-]{1,200}$`)
	reDigits = regexp.MustCompile(`^[0-9*#]{0,12}$`)
)

func quote(s string) string { return `"` + s + `"` }

func (s *Session) Answer() error {
	_, _, err := s.cmd(10*time.Second, "ANSWER")
	return err
}

func (s *Session) Hangup() { s.cmd(5*time.Second, "HANGUP") }

// Stream plays file; returns the digit pressed (if in escape) or "".
func (s *Session) Stream(file, escape string) (string, error) {
	if !reFile.MatchString(file) || strings.Contains(file, "..") || !reDigits.MatchString(escape) {
		return "", errors.New("invalid file or digits")
	}
	n, _, err := s.cmd(10*time.Minute, "STREAM", "FILE", file, quote(escape))
	if err != nil {
		return "", err
	}
	if n > 0 {
		return string(rune(n)), nil
	}
	return "", nil
}

// GetData plays file then collects up to max digits.
func (s *Session) GetData(file string, timeout time.Duration, max int) (string, error) {
	if !reFile.MatchString(file) || strings.Contains(file, "..") || max < 1 || max > 12 {
		return "", errors.New("invalid arguments")
	}
	ms := strconv.Itoa(int(timeout / time.Millisecond))
	raw, _, err := s.rawCmd(10*time.Minute, "GET", "DATA", file, ms, strconv.Itoa(max))
	if err != nil {
		return "", err
	}
	if !reDigits.MatchString(raw) {
		return "", nil
	}
	return raw, nil
}

// WaitDigit waits for one DTMF digit.
func (s *Session) WaitDigit(timeout time.Duration) (string, error) {
	n, _, err := s.cmd(timeout+5*time.Second, "WAIT", "FOR", "DIGIT", strconv.Itoa(int(timeout/time.Millisecond)))
	if err != nil {
		return "", err
	}
	if n > 0 {
		return string(rune(n)), nil
	}
	return "", nil
}

// SayTime speaks a time of day (hours and minutes).
func (s *Session) SayTime(t time.Time, tz string) error {
	if !regexp.MustCompile(`^[A-Za-z_]+(/[A-Za-z_+-]+){0,2}$`).MatchString(tz) {
		tz = "UTC"
	}
	_, _, err := s.cmd(time.Minute, "SAY", "DATETIME", strconv.FormatInt(t.Unix(), 10), quote(""), quote("IMp"), tz)
	return err
}

func (s *Session) SayDigits(d string) error {
	if !reDigits.MatchString(d) || d == "" {
		return errors.New("invalid digits")
	}
	_, _, err := s.cmd(time.Minute, "SAY", "DIGITS", d, quote(""))
	return err
}

func (s *Session) SayNumber(n int) error {
	_, _, err := s.cmd(time.Minute, "SAY", "NUMBER", strconv.Itoa(n), quote(""))
	return err
}

// MusicOnHold plays a MOH class for d seconds.
func (s *Session) MusicOnHold(class string, d time.Duration) error {
	if !reFile.MatchString(class) {
		return errors.New("invalid class")
	}
	_, _, err := s.cmd(d+10*time.Second, "EXEC", "MusicOnHold", quote(class+","+strconv.Itoa(int(d.Seconds()))))
	return err
}
