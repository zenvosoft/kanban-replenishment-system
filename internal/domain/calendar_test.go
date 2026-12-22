package domain

import (
	"testing"
	"time"
)

func at(day, hour, minute int) time.Time {
	// 1 June 2026 is a Monday.
	return time.Date(2026, 6, day, hour, minute, 0, 0, time.Local)
}

func TestCards(t *testing.T) {
	tests := []struct {
		name                        string
		demand, hours, lead, safety float64
		qty                         int64
		trigger                     string
		want                        int64
	}{
		{"30 an hour, 4 h, 25 %, 50 a bin", 480, 16, 4, 25, 50, TriggerFirst, 3},
		{"the empty bin needs a replacement", 480, 16, 4, 25, 50, TriggerEmpty, 4},
		{"rounds up", 490, 16, 4, 25, 50, TriggerFirst, 4},
		{"two bins at least", 1, 16, 1, 0, 1000, TriggerEmpty, 2},
		{"no demand", 0, 16, 4, 25, 50, TriggerEmpty, 0},
	}
	for _, x := range tests {
		if got := Cards(x.demand, x.hours, x.lead, x.safety, x.qty, x.trigger); got != x.want {
			t.Errorf("%s: got %d, want %d", x.name, got, x.want)
		}
	}
}

func TestCalendar(t *testing.T) {
	twoShifts := DefaultCalendar() // Mon to Fri, 06:00 to 22:00
	night := Calendar{Days: [7]bool{false, true, true, true, true, true, false}, StartMin: 22 * 60, Hours: 8}
	tests := []struct {
		name     string
		c        Calendar
		from, to time.Time
		want     time.Duration
	}{
		{"inside a day", twoShifts, at(1, 8, 0), at(1, 12, 0), 4 * time.Hour},
		{"over night", twoShifts, at(1, 21, 0), at(2, 7, 0), 2 * time.Hour},
		{"over the weekend", twoShifts, at(5, 21, 0), at(8, 7, 0), 2 * time.Hour},
		{"night shift crosses midnight", night, at(1, 23, 0), at(2, 5, 0), 6 * time.Hour},
		{"Friday night ends on Saturday", night, at(5, 23, 0), at(6, 12, 0), 7 * time.Hour},
		{"backwards", twoShifts, at(2, 8, 0), at(1, 8, 0), 0},
	}
	for _, x := range tests {
		if got := x.c.Between(x.from, x.to); got != x.want {
			t.Errorf("%s: Between gave %s, want %s", x.name, got, x.want)
		}
	}
	if got := twoShifts.Add(at(5, 21, 0), 2*time.Hour); !got.Equal(at(8, 7, 0)) {
		t.Errorf("Add over the weekend gave %s", got.Local())
	}
	if got := night.Add(at(1, 23, 0), 6*time.Hour); !got.Equal(at(2, 5, 0)) {
		t.Errorf("Add over midnight gave %s", got.Local())
	}
	if got := twoShifts.Add(at(1, 3, 0), time.Hour); !got.Equal(at(1, 7, 0)) {
		t.Errorf("Add before the shift gave %s", got.Local())
	}
}

func TestPercentile(t *testing.T) {
	list := []time.Duration{5, 1, 4, 2, 3, 10, 9, 8, 7, 6}
	if got := percentile90(list); got != 9 {
		t.Errorf("got %d, want 9", got)
	}
	if got := percentile90(nil); got != 0 {
		t.Errorf("empty list gave %d", got)
	}
}
