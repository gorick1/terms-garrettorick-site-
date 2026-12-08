package wakeup

import (
	"testing"
	"time"
)

func TestNextAt(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	fri := time.Date(2026, 12, 4, 22, 0, 0, 0, ny) // Friday 10pm
	if got := NextAt(fri, 7, 30, "once", ny); got.Day() != 5 || got.Hour() != 7 {
		t.Errorf("once: %v", got)
	}
	if got := NextAt(fri, 7, 30, "weekdays", ny); got.Weekday() != time.Monday {
		t.Errorf("weekdays should skip to Monday, got %v", got.Weekday())
	}
	if got := NextAt(fri, 23, 0, "daily", ny); got.Day() != 4 {
		t.Errorf("later today expected, got %v", got)
	}
}

func TestParseHHMM(t *testing.T) {
	for in, ok := range map[string]bool{"0730": true, "730": true, "2359": true, "2400": false, "0760": false, "7": false, "*730": false} {
		if _, _, got := parseHHMM(in); got != ok {
			t.Errorf("parseHHMM(%q) = %v", in, got)
		}
	}
}
