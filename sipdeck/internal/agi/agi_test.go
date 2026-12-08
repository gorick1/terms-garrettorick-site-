package agi

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeAsterisk connects to the FastAGI server, sends the environment and
// answers each command from a script.
func TestSessionProtocol(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	got := make(chan []string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go Serve(ctx, addr, slog.New(slog.NewTextHandler(io.Discard, nil)), func(ctx context.Context, s *Session) error {
		if s.Path != "wakeup" || len(s.Args) != 1 || s.Args[0] != "100" {
			t.Errorf("bad session %q %v", s.Path, s.Args)
		}
		d, err := s.GetData("beep", 5*time.Second, 4)
		if err != nil || d != "0730" {
			t.Errorf("GetData = %q, %v", d, err)
		}
		if _, err := s.Stream("bad file\nHANGUP", ""); err == nil {
			t.Error("injection in file name accepted")
		}
		if _, err := s.Stream("../../etc/passwd", ""); err == nil {
			t.Error("path traversal accepted")
		}
		_, err = s.Stream("goodbye", "")
		if err != ErrHangup {
			t.Errorf("expected hangup, got %v", err)
		}
		return nil
	})
	var c net.Conn
	for i := 0; i < 50; i++ {
		if c, err = net.Dial("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("agi_network: yes\nagi_network_script: wakeup\nagi_arg_1: 100\n\n"))
	r := bufio.NewReader(c)
	var cmds []string
	replies := []string{"200 result=0730 (timeout)", "200 result=-1"}
	for _, rep := range replies {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, strings.TrimSpace(line))
		c.Write([]byte(rep + "\n"))
	}
	got <- cmds
	want := []string{`GET DATA beep 5000 4`, `STREAM FILE goodbye ""`}
	for i, w := range want {
		if cmds[i] != w {
			t.Errorf("command %d = %q, want %q", i, cmds[i], w)
		}
	}
}
