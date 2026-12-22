package domain

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/store"
)

// Figures are the cycles and faults of a robot in some time.
//
//	faults per 1000 cycles = faults / cycles x 1000
//	time between faults    = running time / faults
//	mean fault             = time in faults / faults
//	technical availability = running time / (running time + time in faults)
//
// Running time is the length of all cycles, with waiting for others, without
// time in faults. A fault counts with its whole length in the period in which
// it started.
type Figures struct {
	Stats
	Faults int
	Short  int // of these, short stops
	Down   time.Duration
}

func (f *Figures) merge(o Figures) {
	f.Stats.merge(o.Stats)
	f.Faults += o.Faults
	f.Short += o.Short
	f.Down += o.Down
}

// PerThousand is the number of faults in 1000 cycles.
func (f Figures) PerThousand() float64 { return ratio(float64(f.Faults), float64(f.N)) * 1000 }

// Running is the working time of the robot.
func (f Figures) Running() time.Duration { return time.Duration(f.Run * float64(time.Second)) }

// Between is the mean running time between faults.
func (f Figures) Between() time.Duration {
	if f.Faults == 0 {
		return 0
	}
	return f.Running() / time.Duration(f.Faults)
}

// MeanFault is the mean length of a fault.
func (f Figures) MeanFault() time.Duration {
	if f.Faults == 0 {
		return 0
	}
	return f.Down / time.Duration(f.Faults)
}

// Availability in percent.
func (f Figures) Availability() float64 {
	return ratio(float64(f.Running()), float64(f.Running()+f.Down)) * 100
}

// Filter selects cycles and faults. Zero fields select everything.
type Filter struct {
	From, To  time.Time // [From, To)
	RobotID   int64
	ProgramID int64
	CellID    int64
}

// collect sums cycles and faults by robot and program.
func (s *Service) collect(tx *store.Tx, f Filter) map[refKey]*Figures {
	robots := map[int64]bool{}
	for _, r := range s.robots.List(tx, func(r Robot) bool {
		return (f.RobotID == 0 || r.ID == f.RobotID) && (f.CellID == 0 || r.CellID == f.CellID)
	}) {
		robots[r.ID] = true
	}
	out := map[refKey]*Figures{}
	at := func(robot, program int64) *Figures {
		k := refKey{robot, program}
		if out[k] == nil {
			out[k] = &Figures{}
		}
		return out[k]
	}
	// Count visits every bucket without building a list.
	s.buckets.Count(tx, func(b Bucket) bool {
		if robots[b.RobotID] && (f.ProgramID == 0 || b.ProgramID == f.ProgramID) && !b.Hour.Before(f.From) && b.Hour.Before(f.To) {
			at(b.RobotID, b.ProgramID).Stats.merge(b.Stats)
		}
		return false
	})
	short := time.Duration(s.rules(tx).ShortStop) * time.Second
	for _, x := range s.faultsIn(tx, f) {
		g := at(x.RobotID, x.ProgramID)
		g.Faults++
		g.Down += x.Length()
		if x.Length() <= short {
			g.Short++
		}
	}
	return out
}

// faultsIn lists the counting faults that started in the filter.
func (s *Service) faultsIn(tx *store.Tx, f Filter) []Fault {
	robots := map[int64]bool{}
	for _, r := range s.robots.List(tx, func(r Robot) bool { return f.CellID == 0 || r.CellID == f.CellID }) {
		robots[r.ID] = true
	}
	return s.faults.List(tx, func(x Fault) bool {
		return !x.Void && robots[x.RobotID] && (f.RobotID == 0 || x.RobotID == f.RobotID) && (f.ProgramID == 0 || x.ProgramID == f.ProgramID) &&
			!x.At.Before(f.From) && x.At.Before(f.To)
	})
}

// Row is one robot in the comparison.
type Row struct {
	Robot   Robot
	Cell    Cell
	Program Program // on the robot page only
	Figures
	Enough bool // at least the minimum number of cycles
	Best   bool // the fastest robot on this program
	// Behind is how much slower the robot is than the best one, in percent:
	// (median - best median) / best median x 100.
	Behind float64
	// Lost is the time that the difference to the best robot cost:
	// timed cycles x (median - best median).
	Lost      time.Duration
	Compared  bool // another robot runs the same program
	Reference Reference
	HasRef    bool
	// Q holds the own times that 10, 25, 50, 75 and 90% of the cycles do not
	// exceed.
	Q [5]float64
}

// Drift is how much slower the robot is than its reference, in percent.
func (r Row) Drift() float64 {
	return ratio(r.Median()-r.Reference.Median, r.Reference.Median) * 100
}

// ProgramGap compares the robots on one program.
type ProgramGap struct {
	Program  Program
	Robots   int
	N        int
	Best     Row
	Worst    Row
	Lost     time.Duration
	OverGoal bool // even the best robot misses the target
}

// Comparison is the page that compares robots.
type Comparison struct {
	Program  Program // empty for all programs
	Rows     []Row   // one program: fastest first; all programs: most faults first
	Gaps     []ProgramGap
	Min      int64
	Lost     time.Duration
	Total    Figures
	FaultLow int64 // robot with the lowest fault rate
}

// Compare compares robots on one program, or gives an overview of all.
func (s *Service) Compare(f Filter) (Comparison, error) {
	var out Comparison
	err := s.db.View(func(tx *store.Tx) error {
		rules := s.rules(tx)
		out.Min = rules.MinCycles
		if f.ProgramID != 0 {
			var err error
			if out.Program, err = s.programs.Get(tx, f.ProgramID); err != nil {
				return err
			}
		}
		robots, cells, programs := map[int64]Robot{}, map[int64]Cell{}, map[int64]Program{}
		for _, r := range s.robots.List(tx, nil) {
			robots[r.ID] = r
		}
		for _, c := range s.cells.List(tx, nil) {
			cells[c.ID] = c
		}
		for _, p := range s.programs.List(tx, nil) {
			programs[p.ID] = p
		}
		refs := s.latestReferences(tx)
		byProgram := map[int64][]Row{}
		for k, g := range s.collect(tx, f) {
			r := Row{Robot: robots[k.robot], Cell: cells[robots[k.robot].CellID], Figures: *g, Enough: int64(g.Timed()) >= rules.MinCycles}
			r.Reference, r.HasRef = refs[k]
			for i, q := range []float64{.1, .25, .5, .75, .9} {
				r.Q[i] = g.Quantile(q)
			}
			byProgram[k.program] = append(byProgram[k.program], r)
		}
		total := map[int64]*Row{}
		for id, rows := range byProgram {
			sort.Slice(rows, func(i, j int) bool {
				a, b := rows[i], rows[j]
				if a.Enough != b.Enough {
					return a.Enough
				}
				if a.Median() != b.Median() {
					return a.Median() < b.Median()
				}
				return a.Robot.ID < b.Robot.ID
			})
			gap := ProgramGap{Program: programs[id]}
			enough := 0
			for _, r := range rows {
				if r.Enough {
					enough++
				}
			}
			for i := range rows {
				r := &rows[i]
				gap.N += r.N
				if r.Enough && enough > 1 {
					r.Compared, r.Best = true, i == 0
					diff := r.Median() - rows[0].Median()
					r.Behind = ratio(diff, rows[0].Median()) * 100
					r.Lost = time.Duration(diff * float64(r.Timed()) * float64(time.Second))
					gap.Lost += r.Lost
					gap.Worst = *r
				}
				t := total[r.Robot.ID]
				if t == nil {
					t = &Row{Robot: r.Robot, Cell: r.Cell}
					total[r.Robot.ID] = t
				}
				t.Figures.merge(r.Figures)
				t.Lost += r.Lost
				t.Compared = t.Compared || r.Compared
				out.Total.merge(r.Figures)
			}
			out.Lost += gap.Lost
			gap.Robots = enough
			if id != 0 && enough > 0 {
				gap.Best = rows[0]
				gap.OverGoal = gap.Program.Target > 0 && rows[0].Median() > gap.Program.Target
				out.Gaps = append(out.Gaps, gap)
			}
			if id == f.ProgramID {
				out.Rows = rows
			}
		}
		if f.ProgramID == 0 {
			out.Rows = nil
			for _, t := range total {
				t.Enough = int64(t.Timed()) >= rules.MinCycles
				out.Rows = append(out.Rows, *t)
			}
			sort.Slice(out.Rows, func(i, j int) bool {
				a, b := out.Rows[i], out.Rows[j]
				if a.PerThousand() != b.PerThousand() {
					return a.PerThousand() > b.PerThousand()
				}
				return a.Robot.Code < b.Robot.Code
			})
		}
		sort.Slice(out.Gaps, func(i, j int) bool {
			a, b := out.Gaps[i], out.Gaps[j]
			if a.Lost != b.Lost {
				return a.Lost > b.Lost
			}
			return a.Program.Code < b.Program.Code
		})
		low := -1.0
		for _, r := range out.Rows {
			if v := r.PerThousand(); r.Enough && (low < 0 || v < low) {
				low, out.FaultLow = v, r.Robot.ID
			}
		}
		return nil
	})
	return out, err
}

// CodeRow is one fault code in the analysis.
type CodeRow struct {
	Code   Code
	N      int
	Down   time.Duration
	Robots int
	Per    []float64 // faults per 1000 cycles for each robot of the matrix
	Counts []int
}

// Named is a number with a name.
type Named struct {
	Label string
	N     int
	Down  time.Duration
}

// Analysis shows where faults come from.
type Analysis struct {
	Total      Figures
	Codes      []CodeRow // most time first
	Robots     []Robot   // columns of the matrix
	Cycles     []int     // cycles of these robots
	Categories []Named
	Hours      []Named // by hour of the day
	Unassigned int     // codes without category
}

// Analyse sums the faults of a period by code, robot, category and hour.
func (s *Service) Analyse(f Filter) (Analysis, error) {
	var out Analysis
	err := s.db.View(func(tx *store.Tx) error {
		cycles := map[int64]int{}
		for k, g := range s.collect(tx, f) {
			cycles[k.robot] += g.N
			out.Total.merge(*g)
		}
		type cell struct{ code, robot int64 }
		counts := map[cell]int{}
		rows := map[int64]*CodeRow{}
		hours := make([]Named, 24)
		cats := map[string]*Named{}
		seen := map[int64]bool{}
		for _, x := range s.faultsIn(tx, f) {
			r := rows[x.CodeID]
			if r == nil {
				c, err := s.codes.Get(tx, x.CodeID)
				if err != nil {
					return err
				}
				r = &CodeRow{Code: c}
				rows[x.CodeID] = r
			}
			r.N++
			r.Down += x.Length()
			counts[cell{x.CodeID, x.RobotID}]++
			seen[x.RobotID] = true
			h := x.At.Local().Hour()
			hours[h].N++
			hours[h].Down += x.Length()
			label := r.Code.CategoryText()
			if cats[label] == nil {
				cats[label] = &Named{Label: label}
			}
			cats[label].N++
			cats[label].Down += x.Length()
		}
		for _, r := range byLabel(s.robots.List(tx, func(r Robot) bool { return seen[r.ID] || cycles[r.ID] > 0 })) {
			out.Robots = append(out.Robots, r)
			out.Cycles = append(out.Cycles, cycles[r.ID])
		}
		for id, r := range rows {
			for i, robot := range out.Robots {
				n := counts[cell{id, robot.ID}]
				if n > 0 {
					r.Robots++
				}
				r.Counts = append(r.Counts, n)
				r.Per = append(r.Per, ratio(float64(n), float64(out.Cycles[i]))*1000)
			}
			if r.Code.Category == "" {
				out.Unassigned++
			}
			out.Codes = append(out.Codes, *r)
		}
		sort.Slice(out.Codes, func(i, j int) bool {
			a, b := out.Codes[i], out.Codes[j]
			if a.Down != b.Down {
				return a.Down > b.Down
			}
			return a.Code.ID < b.Code.ID
		})
		for _, c := range cats {
			out.Categories = append(out.Categories, *c)
		}
		sort.Slice(out.Categories, func(i, j int) bool {
			a, b := out.Categories[i], out.Categories[j]
			if a.Down != b.Down {
				return a.Down > b.Down
			}
			return a.Label < b.Label
		})
		for h, x := range hours {
			if x.N > 0 {
				x.Label = time.Date(2000, 1, 1, h, 0, 0, 0, time.UTC).Format("15:04")
				out.Hours = append(out.Hours, x)
			}
		}
		return nil
	})
	return out, err
}

// FaultRow is a fault with its names.
type FaultRow struct {
	Fault
	Robot   Robot
	Code    Code
	Program Program
}

func (s *Service) faultRow(tx *store.Tx, f Fault) FaultRow {
	r := FaultRow{Fault: f}
	// Robots, codes and programs are never deleted.
	r.Robot, _ = s.robots.Get(tx, f.RobotID)
	r.Code, _ = s.codes.Get(tx, f.CodeID)
	r.Program, _ = s.programs.Get(tx, f.ProgramID)
	return r
}

// FaultFilter selects faults for the log.
type FaultFilter struct {
	Filter
	CodeID   int64
	Category string
	Text     string
	OpenOnly bool
}

// Faults lists faults that started in the filter, newest first. Open faults
// always appear, whenever they started.
func (s *Service) Faults(f FaultFilter) (out []FaultRow, err error) {
	text := strings.ToLower(f.Text)
	err = s.db.View(func(tx *store.Tx) error {
		for _, x := range s.faults.List(tx, func(x Fault) bool {
			return (f.RobotID == 0 || x.RobotID == f.RobotID) && (f.CodeID == 0 || x.CodeID == f.CodeID) &&
				(x.Open() || (!f.OpenOnly && !x.At.Before(f.From) && x.At.Before(f.To)))
		}) {
			r := s.faultRow(tx, x)
			if (f.Category != "" && r.Code.Category != f.Category) || (f.CellID != 0 && r.Robot.CellID != f.CellID) ||
				!strings.Contains(strings.ToLower(r.Code.Label()+" "+r.Note+" "+strings.Join(r.Also, " ")), text) {
				continue
			}
			out = append(out, r)
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out, err
}

// FaultByID returns one fault.
func (s *Service) FaultByID(id int64) (r FaultRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		f, err := s.faults.Get(tx, id)
		if err != nil {
			return err
		}
		r = s.faultRow(tx, f)
		return nil
	})
	return r, err
}

// States of a robot on the live page.
const (
	Working  = "working"
	Standing = "standing"
	InFault  = "fault"
	Unknown  = "unknown"
)

// Tile is a robot on the live page.
type Tile struct {
	Robot   Robot
	Cell    Cell
	State   string
	Since   time.Time
	Fault   FaultRow
	Program Program
	Last    Cycle
	Today   Figures
	Bars    []Cycle // last cycles, oldest first
}

// StateText names the state.
func (t Tile) StateText() string {
	switch t.State {
	case Working:
		return "Working"
	case Standing:
		return "Standing"
	case InFault:
		return "Fault"
	}
	return "No cycle yet"
}

// Note is something on the live page that needs a person.
type Note struct {
	Kind  string // "bad" or "warn"
	Robot Robot
	Text  string
	Link  string
}

// Board is the live page.
type Board struct {
	Settings Settings
	Tiles    []Tile
	Notes    []Note
	Working  int
	Standing int
	Faulty   int
	Today    Figures
}

// Board collects the present state of all robots in use.
func (s *Service) Board(cellID int64) (Board, error) {
	var b Board
	now := time.Now()
	err := s.db.View(func(tx *store.Tx) error {
		rules := s.rules(tx)
		b.Settings = rules
		today := map[int64]*Figures{}
		for k, g := range s.collect(tx, Filter{From: midnight(now), To: now.Add(time.Hour), CellID: cellID}) {
			if today[k.robot] == nil {
				today[k.robot] = &Figures{}
			}
			today[k.robot].merge(*g)
		}
		drift := s.collect(tx, Filter{From: now.AddDate(0, 0, -int(rules.DriftDays)), To: now.Add(time.Hour), CellID: cellID})
		refs := s.latestReferences(tx)
		type repeat struct{ robot, code int64 }
		repeats := map[repeat]int{}
		open := map[int64]Fault{}
		for _, f := range s.faults.List(tx, func(f Fault) bool { return f.Open() || f.At.After(now.Add(-24*time.Hour)) }) {
			if f.Open() {
				open[f.RobotID] = f
			}
			if !f.Void {
				repeats[repeat{f.RobotID, f.CodeID}]++
			}
		}
		recent := map[int64][]Cycle{}
		for _, r := range s.recents.List(tx, nil) {
			recent[r.RobotID] = r.Cycles
		}
		for _, r := range byLabel(s.robots.List(tx, func(r Robot) bool { return r.Active && (cellID == 0 || r.CellID == cellID) })) {
			t := Tile{Robot: r, State: Unknown, Bars: recent[r.ID]}
			t.Cell, _ = s.cells.Get(tx, r.CellID)
			if g := today[r.ID]; g != nil {
				t.Today = *g
				b.Today.merge(*g)
			}
			if n := len(t.Bars); n > 0 {
				t.Last = t.Bars[n-1]
				t.Program, _ = s.programs.Get(tx, t.Last.Program)
				t.State, t.Since = Working, t.Last.End
				if now.Sub(t.Last.End) > time.Duration(r.IdleMin)*time.Minute {
					t.State = Standing
				}
			}
			if f, ok := open[r.ID]; ok {
				t.State, t.Since, t.Fault = InFault, f.At, s.faultRow(tx, f)
			}
			switch t.State {
			case Working:
				b.Working++
				if t.Last.Override < 100 {
					b.Notes = append(b.Notes, Note{"warn", r, "Runs at " + number(float64(t.Last.Override)) + "% speed. Set it back after teaching or tests.", "/robots/" + id(r.ID)})
				}
			case Standing:
				b.Standing++
			case InFault:
				b.Faulty++
			}
			for k, n := range repeats {
				if k.robot == r.ID && int64(n) >= rules.Repeat {
					c, _ := s.codes.Get(tx, k.code)
					b.Notes = append(b.Notes, Note{"bad", r, c.Label() + " came " + number(float64(n)) + " times in 24 hours.", "/faults?robot=" + id(r.ID) + "&code=" + id(k.code)})
				}
			}
			for k, g := range drift {
				ref, ok := refs[k]
				if !ok || k.robot != r.ID || int64(g.Timed()) < rules.MinCycles {
					continue
				}
				if p := ratio(g.Median()-ref.Median, ref.Median) * 100; p > rules.DriftPct {
					prog, _ := s.programs.Get(tx, k.program)
					b.Notes = append(b.Notes, Note{"warn", r, number(p) + "% slower than its reference on " + prog.Label() + ": " + number(g.Median()) + " s instead of " + number(ref.Median) + " s.",
						"/robots/" + id(r.ID) + "?program=" + id(k.program)})
				}
			}
			b.Tiles = append(b.Tiles, t)
		}
		return nil
	})
	sort.SliceStable(b.Notes, func(i, j int) bool {
		if b.Notes[i].Kind != b.Notes[j].Kind {
			return b.Notes[i].Kind == "bad"
		}
		if b.Notes[i].Robot.ID != b.Notes[j].Robot.ID {
			return b.Notes[i].Robot.Code < b.Notes[j].Robot.Code
		}
		return b.Notes[i].Text < b.Notes[j].Text
	})
	return b, err
}

// DayPoint is one day of a robot on one program.
type DayPoint struct {
	Day time.Time
	Figures
}

// RobotView is everything on a robot page.
type RobotView struct {
	Tile
	Programs  []Program // that the robot ran in the period
	Rows      []Row     // by program
	Program   Program   // chosen for the trend
	Days      []DayPoint
	Reference Reference
	HasRef    bool
	Faults    []FaultRow // newest first
}

// RobotDetail loads a robot page. programID zero chooses the program with the
// most cycles.
func (s *Service) RobotDetail(robotID, programID int64, from, to time.Time) (RobotView, error) {
	var v RobotView
	r, err := s.Robot(robotID)
	if err != nil {
		return v, err
	}
	board, err := s.Board(r.CellID)
	if err != nil {
		return v, err
	}
	v.Tile = Tile{Robot: r, State: Unknown}
	for _, t := range board.Tiles {
		if t.Robot.ID == robotID {
			v.Tile = t
		}
	}
	err = s.db.View(func(tx *store.Tx) error {
		v.Cell, _ = s.cells.Get(tx, r.CellID)
		refs := s.latestReferences(tx)
		for k, g := range s.collect(tx, Filter{From: from, To: to, RobotID: robotID}) {
			p, err := s.programs.Get(tx, k.program)
			if err != nil {
				p = Program{Code: "No program"} // faults before the first cycle
			} else {
				v.Programs = append(v.Programs, p)
			}
			row := Row{Robot: r, Program: p, Figures: *g}
			row.Reference, row.HasRef = refs[k]
			v.Rows = append(v.Rows, row)
		}
		sort.Slice(v.Rows, func(i, j int) bool {
			if v.Rows[i].N != v.Rows[j].N {
				return v.Rows[i].N > v.Rows[j].N
			}
			return v.Rows[i].Program.ID < v.Rows[j].Program.ID
		})
		byLabel(v.Programs)
		if programID == 0 && len(v.Rows) > 0 {
			programID = v.Rows[0].Program.ID
		}
		if programID != 0 {
			if v.Program, err = s.programs.Get(tx, programID); err != nil {
				return err
			}
			v.Reference, v.HasRef = refs[refKey{robotID, programID}]
			days := map[string]*DayPoint{}
			for _, b := range s.buckets.List(tx, func(b Bucket) bool {
				return b.RobotID == robotID && b.ProgramID == programID && !b.Hour.Before(from) && b.Hour.Before(to)
			}) {
				day := midnight(b.Hour)
				key := day.Format(dayFormat)
				if days[key] == nil {
					days[key] = &DayPoint{Day: day}
				}
				days[key].Stats.merge(b.Stats)
			}
			for _, d := range days {
				if d.Timed() > 0 {
					v.Days = append(v.Days, *d)
				}
			}
			sort.Slice(v.Days, func(i, j int) bool { return v.Days[i].Day.Before(v.Days[j].Day) })
		}
		list := s.faults.List(tx, func(f Fault) bool { return f.RobotID == robotID })
		sort.SliceStable(list, func(i, j int) bool { return list[i].At.After(list[j].At) })
		for i := 0; i < len(list) && i < 15; i++ {
			v.Faults = append(v.Faults, s.faultRow(tx, list[i]))
		}
		return nil
	})
	return v, err
}

// Effect compares the fault rate before and after a fix.
type Effect struct {
	Days                      int // length of both periods
	Before, After             int // faults
	BeforeCycles, AfterCycles int
}

// BeforeRate is the number of faults in 1000 cycles before the fix.
func (e Effect) BeforeRate() float64 {
	return ratio(float64(e.Before), float64(e.BeforeCycles)) * 1000
}

// AfterRate is the number of faults in 1000 cycles after the fix.
func (e Effect) AfterRate() float64 {
	return ratio(float64(e.After), float64(e.AfterCycles)) * 1000
}

// Known reports whether both periods have cycles.
func (e Effect) Known() bool { return e.BeforeCycles > 0 && e.AfterCycles > 0 }

// Change of the rate in percent; negative is better.
func (e Effect) Change() float64 { return ratio(e.AfterRate()-e.BeforeRate(), e.BeforeRate()) * 100 }

// FixRow is a fix with its names and effect.
type FixRow struct {
	Fix
	Code   Code
	Robot  Robot
	Effect Effect
}

const maxEffectDays = 30

func (s *Service) fixRow(tx *store.Tx, f Fix) FixRow {
	r := FixRow{Fix: f}
	r.Code, _ = s.codes.Get(tx, f.CodeID)
	r.Robot, _ = s.robots.Get(tx, f.RobotID)
	if f.DoneAt.IsZero() {
		return r
	}
	// Cycles are stored by clock hour, so both periods meet at a full hour.
	split := hourOf(f.DoneAt)
	r.Effect.Days = min(maxEffectDays, int(time.Since(split).Hours()/24)+1)
	length := time.Duration(r.Effect.Days) * 24 * time.Hour
	count := func(from, to time.Time) (faults, cycles int) {
		filter := Filter{From: from, To: to, RobotID: f.RobotID}
		for _, g := range s.collect(tx, filter) {
			cycles += g.N
		}
		for _, x := range s.faultsIn(tx, filter) {
			if x.CodeID == f.CodeID {
				faults++
			}
		}
		return faults, cycles
	}
	r.Effect.Before, r.Effect.BeforeCycles = count(split.Add(-length), split)
	r.Effect.After, r.Effect.AfterCycles = count(split, split.Add(length))
	return r
}

// Fixes lists fixes: open ones first, then those that are watched.
func (s *Service) Fixes(state string, robotID int64) (out []FixRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		for _, f := range s.fixes.List(tx, func(f Fix) bool { return (state == "" || f.State == state) && (robotID == 0 || f.RobotID == robotID) }) {
			out = append(out, s.fixRow(tx, f))
		}
		return nil
	})
	order := map[string]int{FixOpen: 0, FixDone: 1, FixWorked: 2}
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].State] < order[out[j].State] })
	return out, err
}

// FixByID returns one fix.
func (s *Service) FixByID(id int64) (r FixRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		f, err := s.fixes.Get(tx, id)
		if err != nil {
			return err
		}
		r = s.fixRow(tx, f)
		return nil
	})
	return r, err
}

// number writes a number with at most two decimals.
func number(v float64) string { return strconv.FormatFloat(round(v, 2), 'f', -1, 64) }

func id(v int64) string { return strconv.FormatInt(v, 10) }
