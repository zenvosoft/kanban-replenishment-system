// Package domain holds the rules of kanban loops: parts travel in containers
// between a store and a point of use, and every container carries a card. An
// empty container sends its card back as a signal to refill. The package knows
// nothing about HTTP.
package domain

import (
	"fmt"
	"strings"
	"time"

	"zenvosoft.com/kanban-replenishment-system/internal/platform/audit"
	"zenvosoft.com/kanban-replenishment-system/internal/platform/store"
)

// When a card is sent back.
const (
	TriggerEmpty = "empty" // when the last piece has left the container
	TriggerFirst = "first" // when the first piece is taken out
)

// Card states. Where an active card is follows from its signal.
const (
	CardActive    = "active"
	CardLost      = "lost"
	CardWithdrawn = "withdrawn"
)

// Signal states.
const (
	SignalOpen      = "open"  // waiting to be picked
	SignalShort     = "short" // the store has nothing to pick
	SignalPicked    = "picked"
	SignalDelivered = "delivered"
	SignalCancelled = "cancelled" // raised by mistake, or its card was withdrawn
)

// Part is a material kept at the line.
type Part struct {
	store.Meta
	Number      string `json:"number"`
	Description string `json:"description"`
	Unit        string `json:"unit"`
	Active      bool   `json:"active"`
}

// Label is the part number and description.
func (p Part) Label() string { return p.Number + " " + p.Description }

// Route is the round a material handler walks or drives.
type Route struct {
	store.Meta
	Name        string `json:"name"`
	IntervalMin int64  `json:"interval_min"` // planned minutes between two rounds
	Note        string `json:"note"`
	Active      bool   `json:"active"`
}

// Point is a point of use: the rack at one station.
type Point struct {
	store.Meta
	Code    string `json:"code"`
	Name    string `json:"name"`
	Line    string `json:"line"`
	RouteID int64  `json:"route_id"`
	Stop    int64  `json:"stop"` // order of the stop on the route
	Active  bool   `json:"active"`
}

// Label is the code and name.
func (p Point) Label() string { return p.Code + " " + p.Name }

// Loop is the agreement for one part at one point of use: how much is in a
// container, where it comes from and how fast it has to come.
type Loop struct {
	store.Meta
	PartID      int64   `json:"part_id"`
	PointID     int64   `json:"point_id"`
	Source      string  `json:"source"`    // address in the store or supermarket
	Container   string  `json:"container"` // kind of bin or box
	Qty         int64   `json:"qty"`       // pieces in a full container
	DailyDemand float64 `json:"daily_demand"`
	LeadHours   float64 `json:"lead_hours"` // working hours from signal to delivery
	Safety      float64 `json:"safety"`     // percent on top of the demand
	Trigger     string  `json:"trigger"`
	Rev         int64   `json:"rev"` // goes up when the text on the cards changes
	Note        string  `json:"note"`
	Active      bool    `json:"active"`
}

// TriggerText says when the card goes back.
func (l Loop) TriggerText() string {
	if l.Trigger == TriggerFirst {
		return "When the first piece is taken"
	}
	return "When the bin is empty"
}

// Card belongs to one container of a loop.
type Card struct {
	store.Meta
	LoopID     int64     `json:"loop_id"`
	Seq        int64     `json:"seq"`
	Status     string    `json:"status"`
	SignalID   int64     `json:"signal_id"` // the running signal; 0 = container is full at the line
	Fill       int64     `json:"fill"`      // pieces last delivered in the container
	Since      time.Time `json:"since"`     // last delivery; zero before the first one
	Rev        int64     `json:"rev"`       // loop revision on the printed card; 0 = not printed
	PrintedAt  time.Time `json:"printed_at"`
	EndedAt    time.Time `json:"ended_at"`
	ReplacedBy int64     `json:"replaced_by"`
}

// Code is printed on the card, e.g. K12-03.
func (c Card) Code() string { return fmt.Sprintf("K%d-%02d", c.LoopID, c.Seq) }

// Full reports whether the container stands full at the line.
func (c Card) Full() bool { return c.Status == CardActive && c.SignalID == 0 }

// Signal is one refill, from the empty container to the full one.
type Signal struct {
	store.Meta
	CardID      int64     `json:"card_id"`
	LoopID      int64     `json:"loop_id"`
	Status      string    `json:"status"`
	Used        int64     `json:"used"` // pieces that were in the container that came back
	Qty         int64     `json:"qty"`  // pieces wanted
	At          time.Time `json:"at"`
	By          string    `json:"by"`
	Due         time.Time `json:"due"`      // At + agreed replenishment time, in working hours
	LastBin     bool      `json:"last_bin"` // no other full container was left at the line
	TripID      int64     `json:"trip_id"`
	PickedAt    time.Time `json:"picked_at"`
	PickedBy    string    `json:"picked_by"`
	Delivered   int64     `json:"delivered"`
	DeliveredAt time.Time `json:"delivered_at"`
	DeliveredBy string    `json:"delivered_by"`
	WasShort    bool      `json:"was_short"`
	ShortReason string    `json:"short_reason"`
	ShortUntil  time.Time `json:"short_until"` // local date the store expects goods
	EndNote     string    `json:"end_note"`
	Ref         string    `json:"ref"` // reference of a calling system, unique when set
}

// Running reports whether the refill is still under way.
func (s Signal) Running() bool {
	return s.Status == SignalOpen || s.Status == SignalShort || s.Status == SignalPicked
}

// Waiting reports whether the signal is still to be picked.
func (s Signal) Waiting() bool { return s.Status == SignalOpen || s.Status == SignalShort }

// Late reports whether the refill is, or was, later than agreed.
func (s Signal) Late() bool {
	switch {
	case s.Running():
		return time.Now().After(s.Due)
	case s.Status == SignalDelivered:
		return s.DeliveredAt.After(s.Due)
	}
	return false
}

// StatusText is the status in words.
func (s Signal) StatusText() string {
	switch s.Status {
	case SignalOpen:
		return "To pick"
	case SignalShort:
		return "Store is short"
	case SignalPicked:
		return "On the way"
	case SignalDelivered:
		return "Delivered"
	}
	return "Cancelled"
}

// StatusKind is the badge colour.
func (s Signal) StatusKind() string {
	switch s.Status {
	case SignalOpen:
		return "warn"
	case SignalShort:
		return "bad"
	case SignalPicked:
		return "info"
	case SignalDelivered:
		return "good"
	}
	return "muted"
}

// Trip is one round with picked containers.
type Trip struct {
	store.Meta
	RouteID int64     `json:"route_id"`
	By      string    `json:"by"`
	EndedAt time.Time `json:"ended_at"` // set when nothing is left on the cart
}

// Starvation is a time during which a point of use had no full container.
type Starvation struct {
	store.Meta
	LoopID   int64     `json:"loop_id"`
	SignalID int64     `json:"signal_id"` // the signal that emptied the line; 0 = a card was lost
	StartAt  time.Time `json:"start_at"`
	EndAt    time.Time `json:"end_at"` // zero while it lasts
}

// Service holds the tables and applies the rules.
type Service struct {
	db    *store.DB
	audit *audit.Log

	settings    *store.Table[Calendar, *Calendar]
	parts       *store.Table[Part, *Part]
	routes      *store.Table[Route, *Route]
	points      *store.Table[Point, *Point]
	loops       *store.Table[Loop, *Loop]
	cards       *store.Table[Card, *Card]
	signals     *store.Table[Signal, *Signal]
	trips       *store.Table[Trip, *Trip]
	starvations *store.Table[Starvation, *Starvation]
}

// New registers the tables. Call it before the application runs.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db:          db,
		audit:       log,
		settings:    store.NewTable[Calendar](db, "calendar"),
		parts:       store.NewTable[Part](db, "parts"),
		routes:      store.NewTable[Route](db, "routes"),
		points:      store.NewTable[Point](db, "points"),
		loops:       store.NewTable[Loop](db, "loops"),
		cards:       store.NewTable[Card](db, "cards"),
		signals:     store.NewTable[Signal](db, "signals"),
		trips:       store.NewTable[Trip](db, "trips"),
		starvations: store.NewTable[Starvation](db, "starvations"),
	}
}

// Today is local midnight at the start of the current day.
func Today() time.Time { return midnight(time.Now()) }

func midnight(t time.Time) time.Time {
	y, m, d := t.Local().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// has is a case-insensitive "contains" for searches.
func has(text, q string) bool {
	return q == "" || strings.Contains(strings.ToLower(text), strings.ToLower(q))
}

// code normalises numbers and codes that people type or scan.
func code(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

func moment(t time.Time) string { return t.Local().Format("2 Jan 15:04") }
