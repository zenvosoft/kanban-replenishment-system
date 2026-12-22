package domain

import (
	"fmt"
	"math"
	"strings"
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/platform/fault"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/store"
)

// Calendar is the working time of the plant. A refill that is signalled ten
// minutes before the end of the last shift is not late the next morning, so
// replenishment times are measured in working hours only.
type Calendar struct {
	store.Meta
	Days     [7]bool `json:"days"`      // Sunday first, as in time.Weekday
	StartMin int64   `json:"start_min"` // minutes after midnight
	Hours    float64 `json:"hours"`     // working hours from the start; may cross midnight
}

// DefaultCalendar is two shifts from Monday to Friday.
func DefaultCalendar() Calendar {
	return Calendar{Days: [7]bool{false, true, true, true, true, true, false}, StartMin: 6 * 60, Hours: 16}
}

// Text describes the working time.
func (c Calendar) Text() string {
	var days []string
	for _, d := range []time.Weekday{1, 2, 3, 4, 5, 6, 0} {
		if c.Days[d] {
			days = append(days, d.String()[:3])
		}
	}
	return fmt.Sprintf("%s from %s for %g hours", strings.Join(days, ", "), c.Start(), c.Hours)
}

// Start is the start time as HH:MM.
func (c Calendar) Start() string { return fmt.Sprintf("%02d:%02d", c.StartMin/60, c.StartMin%60) }

// window is the working time that starts on the given local day.
func (c Calendar) window(day time.Time) (start, end time.Time, ok bool) {
	if !c.Days[day.Weekday()] {
		return start, end, false
	}
	y, m, d := day.Date()
	start = time.Date(y, m, d, 0, int(c.StartMin), 0, 0, time.Local)
	next := time.Date(y, m, d+1, 0, int(c.StartMin), 0, 0, time.Local)
	end = start.Add(time.Duration(c.Hours * float64(time.Hour)))
	if c.Hours >= 24 || end.After(next) { // days with a clock change
		end = next
	}
	return start, end, true
}

// Between is the working time between two moments, or 0 if b is before a.
func (c Calendar) Between(a, b time.Time) time.Duration {
	var total time.Duration
	// Start one day early: a night shift belongs to the day it began.
	for day := midnight(a).AddDate(0, 0, -1); day.Before(b); day = day.AddDate(0, 0, 1) {
		start, end, ok := c.window(day)
		if !ok {
			continue
		}
		if start.Before(a) {
			start = a
		}
		if end.After(b) {
			end = b
		}
		if end.After(start) {
			total += end.Sub(start)
		}
	}
	return total
}

// Add returns the moment when the given working time has passed after t.
func (c Calendar) Add(t time.Time, work time.Duration) time.Time {
	if work <= 0 {
		return t
	}
	day := midnight(t).AddDate(0, 0, -1)
	// Every seven days contain at least one window of at least one hour.
	for limit := int(work.Hours())*7 + 21; limit > 0; limit-- {
		if start, end, ok := c.window(day); ok {
			if start.Before(t) {
				start = t
			}
			if free := end.Sub(start); free > 0 {
				if free >= work {
					return start.Add(work).UTC()
				}
				work -= free
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return day.UTC()
}

// WorkDays converts working time into working days.
func (c Calendar) WorkDays(d time.Duration) float64 { return d.Hours() / c.Hours }

func hours(h float64) time.Duration { return time.Duration(h * float64(time.Hour)) }

// Cards is the number of containers a loop needs.
//
//	cover = demand per working hour x replenishment hours x (1 + safety / 100) / pieces per container
//
// rounded up to whole containers. This is what has to be at the line at the
// moment of the signal. If the signal is sent when the bin is empty, that bin
// covers nothing any more, so one more container is needed. If it is sent with
// the first piece, the opened container still counts.
func Cards(dailyDemand, hoursPerDay, leadHours, safety float64, qty int64, trigger string) int64 {
	if dailyDemand <= 0 || hoursPerDay <= 0 || leadHours <= 0 || qty < 1 {
		return 0
	}
	cover := dailyDemand / hoursPerDay * leadHours * (1 + safety/100) / float64(qty)
	n := int64(math.Ceil(cover - 1e-9)) // 3.0000000001 is three, not four
	n = max(n, 1)
	if trigger == TriggerEmpty {
		n++
	}
	return n
}

// calendar returns the stored working time or the default.
func (s *Service) calendar(tx *store.Tx) Calendar {
	if c, ok := s.settings.First(tx, nil); ok {
		return c
	}
	return DefaultCalendar()
}

// Calendar returns the working time.
func (s *Service) Calendar() (Calendar, error) {
	var c Calendar
	err := s.db.View(func(tx *store.Tx) error {
		c = s.calendar(tx)
		return nil
	})
	return c, err
}

// SaveCalendar changes the working time. Running signals keep the due time
// they were promised.
func (s *Service) SaveCalendar(actor string, in Calendar) error {
	if in.Days == [7]bool{} {
		return fault.Invalid("start", "Choose at least one working day.")
	}
	if in.Hours < 1 || in.Hours > 24 {
		return fault.Invalid("hours", "Working hours must be between 1 and 24.")
	}
	if in.StartMin < 0 || in.StartMin >= 24*60 {
		return fault.Invalid("start", "Enter the start as HH:MM.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		c, found := s.settings.First(tx, nil)
		c.Days, c.StartMin, c.Hours = in.Days, in.StartMin, in.Hours
		var err error
		if found {
			err = s.settings.Update(tx, &c)
		} else {
			err = s.settings.Insert(tx, &c)
		}
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "calendar", c.ID, c.Text())
	})
}
