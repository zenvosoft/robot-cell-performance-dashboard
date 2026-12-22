// Package domain records the cycles and faults of robots and compares robots
// that run the same program.
package domain

import (
	"strings"
	"time"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/store"
)

// Cell is a robot cell or station.
type Cell struct {
	store.Meta
	Code string `json:"code"`
	Name string `json:"name"`
	Area string `json:"area"`
}

// Label is the code with the name.
func (c Cell) Label() string { return strings.TrimSpace(c.Code + " " + c.Name) }

// Robot is one industrial robot.
type Robot struct {
	store.Meta
	Code   string `json:"code"`
	Name   string `json:"name"`
	CellID int64  `json:"cell_id"`
	Maker  string `json:"maker"`
	Model  string `json:"model"`
	Serial string `json:"serial"`
	// IdleMin is the time after the last cycle at which the robot counts as
	// standing.
	IdleMin int64 `json:"idle_min"`
	Active  bool  `json:"active"`
}

// Label is the code with the name.
func (r Robot) Label() string { return strings.TrimSpace(r.Code + " " + r.Name) }

// Type is the maker with the model.
func (r Robot) Type() string { return strings.TrimSpace(r.Maker + " " + r.Model) }

// Program is a robot program or job. Robots that run the same program can be
// compared.
type Program struct {
	store.Meta
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	Target float64 `json:"target"` // seconds of own time, 0 = not set
	Active bool    `json:"active"`
}

// Label is the code with the name.
func (p Program) Label() string { return strings.TrimSpace(p.Code + " " + p.Name) }

// Cycle is one finished cycle.
type Cycle struct {
	End     time.Time `json:"end"`
	Program int64     `json:"program"`
	Seconds float64   `json:"seconds"` // from start to end
	Wait    float64   `json:"wait"`    // part of it spent waiting for others
	// Override is the speed setting of the robot in percent.
	Override int64 `json:"override"`
	NOK      bool  `json:"nok"`
	Broken   bool  `json:"broken"` // a fault happened during the cycle
}

// Own is the time that the robot itself needed.
func (c Cycle) Own() float64 { return c.Seconds - c.Wait }

const recentCycles = 50

// Recent holds the last cycles of a robot.
type Recent struct {
	store.Meta
	RobotID int64   `json:"robot_id"`
	Cycles  []Cycle `json:"cycles"` // oldest first
}

// Bucket sums the cycles of one robot and program that ended in one clock hour.
type Bucket struct {
	store.Meta
	RobotID   int64     `json:"robot_id"`
	ProgramID int64     `json:"program_id"`
	Hour      time.Time `json:"hour"`
	Stats
}

// Fault is one interruption of a robot.
type Fault struct {
	store.Meta
	RobotID   int64     `json:"robot_id"`
	CodeID    int64     `json:"code_id"`
	ProgramID int64     `json:"program_id"`
	At        time.Time `json:"at"`
	ClearedAt time.Time `json:"cleared_at"` // zero while the robot is stopped
	Also      []string  `json:"also"`       // alarms that followed while it was stopped
	TakenBy   string    `json:"taken_by"`
	Note      string    `json:"note"`
	NoteBy    string    `json:"note_by"`
	Void      bool      `json:"void"` // not a real fault: test, teaching, false signal
}

// Open reports whether the robot is still stopped.
func (f Fault) Open() bool { return f.ClearedAt.IsZero() }

// Length is the time until the fault was cleared, or until now.
func (f Fault) Length() time.Duration {
	end := f.ClearedAt
	if end.IsZero() {
		end = time.Now()
	}
	return max(0, end.Sub(f.At))
}

// Categories of faults, in the order of the select box.
var Categories = []struct{ Key, Label string }{
	{"tool", "Gripper and tool"},
	{"part", "Part missing or wrong position"},
	{"process", "Process: weld, glue, screw"},
	{"motion", "Collision and motion"},
	{"safety", "Safety device opened"},
	{"signal", "Sensor and communication"},
	{"robot", "Robot and controller"},
	{"operator", "Operation"},
	{"other", "Other"},
}

// CategoryLabel names a category for people.
func CategoryLabel(key string) string {
	for _, c := range Categories {
		if c.Key == key {
			return c.Label
		}
	}
	return "Not assigned"
}

// Code is an alarm code. New codes are added when a robot sends them first.
type Code struct {
	store.Meta
	Code     string `json:"code"`
	Text     string `json:"text"`
	Category string `json:"category"`
	Remedy   string `json:"remedy"` // what to do at the robot
}

// Label is the code with the text.
func (c Code) Label() string { return strings.TrimSpace(c.Code + " " + c.Text) }

// CategoryText names the category.
func (c Code) CategoryText() string { return CategoryLabel(c.Category) }

// Reference freezes the cycle time of a robot in a good period, so that it can
// be recognised when the robot becomes slower.
type Reference struct {
	store.Meta
	RobotID   int64   `json:"robot_id"`
	ProgramID int64   `json:"program_id"`
	Median    float64 `json:"median"`
	N         int     `json:"n"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	By        string  `json:"by"`
}

// States of a fix.
const (
	FixOpen   = "open"
	FixDone   = "done"
	FixWorked = "worked"
)

// Fix is a lasting repair against a fault code on one robot, or on all robots.
type Fix struct {
	store.Meta
	Title   string    `json:"title"`
	CodeID  int64     `json:"code_id"`
	RobotID int64     `json:"robot_id"` // zero for all robots
	Owner   string    `json:"owner"`
	Due     string    `json:"due"`
	Note    string    `json:"note"`
	State   string    `json:"state"`
	DoneAt  time.Time `json:"done_at"`
	Tries   int       `json:"tries"` // how often it was done without success
}

// StateText names the state.
func (f Fix) StateText() string {
	switch f.State {
	case FixDone:
		return "Done, effect is watched"
	case FixWorked:
		return "Worked"
	}
	return "Open"
}

// Late reports whether an open fix is past its date.
func (f Fix) Late() bool {
	return f.State == FixOpen && f.Due != "" && f.Due < time.Now().Format(dayFormat)
}

// Settings are the rules for the whole site.
type Settings struct {
	store.Meta
	Site      string  `json:"site"`
	MinCycles int64   `json:"min_cycles"` // fewer cycles give no comparison
	DriftPct  float64 `json:"drift_pct"`  // slower than the reference by this much
	DriftDays int64   `json:"drift_days"` // days that are compared with the reference
	Repeat    int64   `json:"repeat"`     // same fault so often in 24 hours
	ShortStop int64   `json:"short_stop"` // seconds up to which a fault is a short stop
	KeepDays  int64   `json:"keep_days"`  // history
	AutoAdd   bool    `json:"auto_add"`   // add unknown programs when a robot sends them
}

func defaults() Settings {
	return Settings{MinCycles: 30, DriftPct: 5, DriftDays: 3, Repeat: 3, ShortStop: 120, KeepDays: 400, AutoAdd: true}
}

const dayFormat = "2006-01-02"

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

func hourOf(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, time.Local).UTC()
}

func midnight(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}
