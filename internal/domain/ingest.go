package domain

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/fault"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/store"
)

const maxDrift = 2 * time.Minute

// CycleIn is a cycle as a robot or a file reports it.
type CycleIn struct {
	Program  string
	End      time.Time
	Seconds  float64
	Wait     float64
	Override int64 // percent, 0 = not reported
	NOK      bool
}

func (c CycleIn) check() error {
	switch {
	case math.IsNaN(c.Seconds) || c.Seconds < .1 || c.Seconds > 36000:
		return fault.Invalid("seconds", "A cycle lasts between 0.1 and 36000 seconds.")
	case math.IsNaN(c.Wait) || c.Wait < 0 || c.Wait > c.Seconds-.05:
		return fault.Invalid("wait", "The waiting time must be shorter than the cycle and not negative.")
	case c.Override < 0 || c.Override > 100:
		return fault.Invalid("override", "The speed setting is between 1 and 100 percent.")
	case strings.TrimSpace(c.Program) == "" || utf8.RuneCountInString(c.Program) > 40:
		return fault.Invalid("program", "The program needs a name with at most 40 characters.")
	}
	return checkTime(c.End)
}

func checkTime(at time.Time) error {
	if at.After(time.Now().Add(maxDrift)) {
		return fault.Invalid("at", "The time %s is in the future.", at.Local().Format("2 Jan 2006 15:04:05"))
	}
	if at.Year() < 2000 {
		return fault.Invalid("at", "The time is missing or not valid.")
	}
	return nil
}

func (s *Service) robotByCode(tx *store.Tx, code string) (Robot, error) {
	r, ok := s.robots.First(tx, func(r Robot) bool { return same(r.Code, code) })
	if !ok {
		return r, store.ErrNotFound
	}
	if !r.Active {
		return r, fault.Invalid("robot", "Robot %s is not in use.", r.Code)
	}
	return r, nil
}

func (s *Service) recent(tx *store.Tx, robotID int64) Recent {
	if v, err := s.recents.Get(tx, s.recentID[robotID]); err == nil && v.RobotID == robotID {
		return v
	}
	v, ok := s.recents.First(tx, func(v Recent) bool { return v.RobotID == robotID })
	if !ok {
		v.RobotID = robotID
	}
	return v
}

type bucketKey struct {
	program int64
	hour    int64
}

// batch collects the changes of several cycles of one robot, so that every
// record is written once.
type batch struct {
	robot    Robot
	recent   Recent
	buckets  map[bucketKey]*Bucket
	faults   []Fault // that touch the cycles, oldest first
	dirty    map[int]bool
	programs map[string]int64
}

func (s *Service) openBatch(tx *store.Tx, r Robot, first time.Time) *batch {
	b := &batch{robot: r, recent: s.recent(tx, r.ID), buckets: map[bucketKey]*Bucket{}, dirty: map[int]bool{}, programs: map[string]int64{}}
	b.faults = s.faults.List(tx, func(f Fault) bool { return f.RobotID == r.ID && !f.Void && (f.Open() || f.ClearedAt.After(first)) })
	sort.SliceStable(b.faults, func(i, j int) bool { return b.faults[i].At.Before(b.faults[j].At) })
	return b
}

func (s *Service) bucket(tx *store.Tx, b *batch, program int64, hour time.Time) *Bucket {
	key := bucketKey{program, hour.Unix()}
	if v := b.buckets[key]; v != nil {
		return v
	}
	fits := func(v Bucket) bool {
		return v.RobotID == b.robot.ID && v.ProgramID == program && v.Hour.Equal(hour)
	}
	v, err := s.buckets.Get(tx, s.bucketID[b.robot.ID])
	if err != nil || !fits(v) {
		var ok bool
		if v, ok = s.buckets.First(tx, fits); !ok {
			v = Bucket{RobotID: b.robot.ID, ProgramID: program, Hour: hour}
		}
	}
	b.buckets[key] = &v
	return &v
}

// program finds a program by its code and adds it when that is allowed.
func (s *Service) program(tx *store.Tx, b *batch, code string) (int64, error) {
	key := strings.ToLower(strings.TrimSpace(code))
	if id := b.programs[key]; id != 0 {
		return id, nil
	}
	p, ok := s.programs.First(tx, func(p Program) bool { return same(p.Code, code) })
	if !ok {
		if !s.rules(tx).AutoAdd {
			return 0, fault.Invalid("program", "There is no program %s.", code)
		}
		p = Program{Code: strings.TrimSpace(code), Active: true}
		if err := s.programs.Insert(tx, &p); err != nil {
			return 0, err
		}
		if err := s.log.Add(tx, b.robot.Code, "added by a robot", "program", p.ID, p.Code); err != nil {
			return 0, err
		}
	}
	b.programs[key] = p.ID
	return p.ID, nil
}

// add counts one cycle. It returns false when the cycle was already stored.
// Cycles of one robot must arrive in the order of their end.
func (s *Service) add(tx *store.Tx, b *batch, in CycleIn, skipOld bool) (bool, error) {
	if err := in.check(); err != nil {
		return false, err
	}
	if in.Override == 0 {
		in.Override = 100
	}
	in.End = in.End.UTC().Truncate(time.Millisecond)
	if n := len(b.recent.Cycles); n > 0 && !in.End.After(b.recent.Cycles[n-1].End) {
		for _, c := range b.recent.Cycles {
			if c.End.Equal(in.End) {
				return false, nil
			}
		}
		if skipOld {
			return false, nil
		}
		return false, fault.Invalid("at", "This cycle ended before the last stored cycle of %s, at %s. Cycles must arrive in order.",
			b.robot.Code, b.recent.Cycles[n-1].End.Local().Format("2 Jan 15:04:05"))
	}
	program, err := s.program(tx, b, in.Program)
	if err != nil {
		return false, err
	}
	c := Cycle{End: in.End, Program: program, Seconds: in.Seconds, Wait: in.Wait, Override: in.Override, NOK: in.NOK}
	start := c.End.Add(-time.Duration(c.Seconds * float64(time.Second)))
	var stopped time.Duration
	for i := range b.faults {
		f := &b.faults[i]
		if f.At.After(c.End) {
			continue
		}
		if f.Open() {
			// The robot works again, so the fault is over, even if nobody said so.
			f.ClearedAt = c.End
			if !f.At.After(start) {
				f.ClearedAt = start
			}
			b.dirty[i] = true
		}
		from, to := f.At, f.ClearedAt
		if from.Before(start) {
			from = start
		}
		if to.After(c.End) {
			to = c.End
		}
		if to.After(from) || (f.At.After(start) && !f.At.After(c.End)) {
			c.Broken = true
			stopped += max(0, to.Sub(from))
		}
	}
	bucket := s.bucket(tx, b, program, hourOf(c.End))
	bucket.addCycle(c, stopped)
	list := append(append([]Cycle(nil), b.recent.Cycles...), c)
	if len(list) > recentCycles {
		list = list[len(list)-recentCycles:]
	}
	b.recent.Cycles = list
	return true, nil
}

func (s *Service) closeBatch(tx *store.Tx, b *batch) error {
	for i := range b.dirty {
		if err := s.faults.Update(tx, &b.faults[i]); err != nil {
			return err
		}
	}
	var latest *Bucket
	for _, v := range b.buckets {
		var err error
		if v.ID == 0 {
			err = s.buckets.Insert(tx, v)
		} else {
			err = s.buckets.Update(tx, v)
		}
		if err != nil {
			return err
		}
		if latest == nil || v.Hour.After(latest.Hour) {
			latest = v
		}
	}
	if latest == nil {
		return nil // only repeated cycles
	}
	// Stale entries are harmless: they are checked before use.
	s.bucketID[b.robot.ID] = latest.ID
	var err error
	if b.recent.ID == 0 {
		err = s.recents.Insert(tx, &b.recent)
	} else {
		err = s.recents.Update(tx, &b.recent)
	}
	s.recentID[b.robot.ID] = b.recent.ID
	return err
}

// Cycle records a cycle from the API.
func (s *Service) Cycle(robot string, in CycleIn) (added bool, err error) {
	if in.End.IsZero() {
		in.End = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.Update(func(tx *store.Tx) error {
		r, err := s.robotByCode(tx, robot)
		if err != nil {
			return err
		}
		b := s.openBatch(tx, r, in.End.Add(-time.Duration(in.Seconds*float64(time.Second))))
		if added, err = s.add(tx, b, in, false); err != nil || !added {
			return err
		}
		return s.closeBatch(tx, b)
	})
	return added, err
}

// FaultIn is a fault as a robot or a file reports it.
type FaultIn struct {
	Code    string
	Text    string
	Program string
	At      time.Time
	Cleared time.Time
}

// What happened to a reported fault.
const (
	FaultNew      = "new"
	FaultFollowed = "followed" // the robot was already stopped
	FaultRepeated = "repeated" // sent twice
)

func (s *Service) addFault(tx *store.Tx, r Robot, in FaultIn) (id int64, result string, err error) {
	in.Code = strings.TrimSpace(in.Code)
	if in.Code == "" || utf8.RuneCountInString(in.Code) > 40 || utf8.RuneCountInString(in.Text) > 200 {
		return 0, "", fault.Invalid("code", "A fault needs a code with at most 40 characters and a text with at most 200.")
	}
	if err := checkTime(in.At); err != nil {
		return 0, "", err
	}
	in.At, in.Cleared = in.At.UTC().Truncate(time.Millisecond), in.Cleared.UTC().Truncate(time.Millisecond)
	if !in.Cleared.IsZero() && in.Cleared.Year() > 1 {
		if in.Cleared.Before(in.At) {
			return 0, "", fault.Invalid("end", "The fault ends before it starts.")
		}
		if err := checkTime(in.Cleared); err != nil {
			return 0, "", err
		}
	} else {
		in.Cleared = time.Time{}
	}
	code, ok := s.codes.First(tx, func(c Code) bool { return same(c.Code, in.Code) })
	switch {
	case !ok:
		code = Code{Code: in.Code, Text: strings.TrimSpace(in.Text)}
		if err := s.codes.Insert(tx, &code); err != nil {
			return 0, "", err
		}
	case code.Text == "" && in.Text != "":
		code.Text = strings.TrimSpace(in.Text)
		if err := s.codes.Update(tx, &code); err != nil {
			return 0, "", err
		}
	}
	if x, hit := s.faults.First(tx, func(f Fault) bool {
		return f.RobotID == r.ID && ((f.CodeID == code.ID && f.At.Equal(in.At)) || (!f.Void && !in.At.Before(f.At) && (f.Open() || in.At.Before(f.ClearedAt))))
	}); hit {
		if x.CodeID == code.ID && x.At.Equal(in.At) {
			return x.ID, FaultRepeated, nil
		}
		for _, a := range x.Also {
			if a == code.Label() {
				return x.ID, FaultFollowed, nil
			}
		}
		if len(x.Also) < 10 {
			x.Also = append(append([]string(nil), x.Also...), code.Label())
			if err := s.faults.Update(tx, &x); err != nil {
				return 0, "", err
			}
		}
		return x.ID, FaultFollowed, nil
	}
	// A fault that arrives late ends at the latest when the next one starts, so
	// that no time counts twice.
	for _, x := range s.faults.List(tx, func(f Fault) bool { return f.RobotID == r.ID && !f.Void && f.At.After(in.At) }) {
		if in.Cleared.IsZero() || in.Cleared.After(x.At) {
			in.Cleared = x.At
		}
	}
	f := Fault{RobotID: r.ID, CodeID: code.ID, At: in.At, ClearedAt: in.Cleared}
	recent := s.recent(tx, r.ID)
	if in.Program != "" {
		p, ok := s.programs.First(tx, func(p Program) bool { return same(p.Code, in.Program) })
		if !ok {
			return 0, "", fault.Invalid("program", "There is no program %s.", in.Program)
		}
		f.ProgramID = p.ID
	}
	for _, c := range recent.Cycles {
		start := c.End.Add(-time.Duration(c.Seconds * float64(time.Second)))
		if f.ProgramID == 0 || (in.Program == "" && !start.After(f.At)) {
			f.ProgramID = c.Program // the program that ran last before the fault
		}
		if c.End.After(f.At) && f.ClearedAt.IsZero() {
			// The fault arrived late: the robot already works again.
			f.ClearedAt = f.At
			if start.After(f.At) {
				f.ClearedAt = start
			}
		}
	}
	if err := s.faults.Insert(tx, &f); err != nil {
		return 0, "", err
	}
	return f.ID, FaultNew, nil
}

// Fault records a fault from the API.
func (s *Service) Fault(robot string, in FaultIn) (id int64, result string, err error) {
	if in.At.IsZero() {
		in.At = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.Update(func(tx *store.Tx) error {
		r, err := s.robotByCode(tx, robot)
		if err != nil {
			return err
		}
		id, result, err = s.addFault(tx, r, in)
		return err
	})
	return id, result, err
}

// Clear ends the open fault of a robot. It reports false when there is none.
func (s *Service) Clear(robot string, at time.Time) (cleared bool, err error) {
	if at.IsZero() {
		at = time.Now()
	}
	if err := checkTime(at); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.Update(func(tx *store.Tx) error {
		r, err := s.robotByCode(tx, robot)
		if err != nil {
			return err
		}
		f, ok := s.faults.First(tx, func(f Fault) bool { return f.RobotID == r.ID && f.Open() })
		if !ok {
			return nil
		}
		if at.Before(f.At) {
			return fault.Invalid("at", "The fault started later, at %s.", f.At.Local().Format("2 Jan 15:04:05"))
		}
		f.ClearedAt, cleared = at.UTC(), true
		return s.faults.Update(tx, &f)
	})
	return cleared, err
}

// changeFault runs a change on a fault by a person.
func (s *Service) changeFault(actor string, id int64, action string, change func(tx *store.Tx, f *Fault) (string, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *store.Tx) error {
		f, err := s.faults.Get(tx, id)
		if err != nil {
			return err
		}
		detail, err := change(tx, &f)
		if err != nil {
			return err
		}
		if err := s.faults.Update(tx, &f); err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "fault", id, detail)
	})
}

// Take records who goes to the robot.
func (s *Service) Take(actor string, id int64) error {
	return s.changeFault(actor, id, "took over", func(_ *store.Tx, f *Fault) (string, error) {
		if !f.Open() {
			return "", fault.Invalid("", "This fault is already cleared.")
		}
		if f.TakenBy == actor {
			return "", fault.Invalid("", "You already look after this fault.")
		}
		f.TakenBy = actor
		return "", nil
	})
}

// ClearByHand ends a fault when the robot does not report it.
func (s *Service) ClearByHand(actor string, id int64) error {
	return s.changeFault(actor, id, "cleared", func(_ *store.Tx, f *Fault) (string, error) {
		if !f.Open() {
			return "", fault.Invalid("", "This fault is already cleared.")
		}
		f.ClearedAt = time.Now().UTC()
		return "after " + f.Length().Round(time.Second).String(), nil
	})
}

// Explain records what was found and done.
func (s *Service) Explain(actor string, id int64, note string) error {
	return s.changeFault(actor, id, "noted", func(_ *store.Tx, f *Fault) (string, error) {
		f.Note, f.NoteBy = note, actor
		return note, nil
	})
}

// SetVoid takes a fault out of all figures, or puts it back.
func (s *Service) SetVoid(actor string, id int64, void bool, reason string) error {
	if void && strings.TrimSpace(reason) == "" {
		return fault.Invalid("", "Give a reason, for example that the robot was being taught.")
	}
	action := "counts again"
	if void {
		action = "does not count"
	}
	return s.changeFault(actor, id, action, func(tx *store.Tx, f *Fault) (string, error) {
		if f.Void == void {
			return "", fault.Invalid("", "The fault already has this setting.")
		}
		if f.Open() {
			return "", fault.Invalid("", "Clear the fault first.")
		}
		f.Void = void
		return reason, nil
	})
}

// ImportResult says what an import did.
type ImportResult struct{ Rows, Added, Skipped int }

// ImportCycles stores the cycles of a file, all or none. Cycles that are not
// later than the last stored one of the robot are skipped.
func (s *Service) ImportCycles(actor, text string) (res ImportResult, err error) {
	t, err := readTable(text, []string{"robot", "end", "program", "seconds"}, "wait", "override", "result")
	if err != nil {
		return res, err
	}
	type line struct {
		no int
		in CycleIn
	}
	byRobot := map[string][]line{}
	for i := range t.rows {
		no := t.no(i)
		in := CycleIn{Program: t.get(i, "program")}
		var ok1, ok2, ok3, ok4 bool
		in.End, ok1 = parseTime(t.get(i, "end"))
		in.Seconds, ok2 = t.number(i, "seconds")
		in.Wait, ok3 = t.number(i, "wait")
		var override float64
		override, ok4 = t.number(i, "override")
		in.Override = int64(override)
		switch strings.ToLower(t.get(i, "result")) {
		case "", "ok", "1":
		case "nok", "nio", "0":
			in.NOK = true
		default:
			return res, fault.Invalid("file", "Line %d: the result must be ok or nok.", no)
		}
		if !ok1 {
			return res, fault.Invalid("file", "Line %d: the time %q is not understood. Use 2026-12-31 06:00:00.", no, t.get(i, "end"))
		}
		if !ok2 || !ok3 || !ok4 {
			return res, fault.Invalid("file", "Line %d: a number is not valid.", no)
		}
		if err := in.check(); err != nil {
			return res, fault.Invalid("file", "Line %d: %v", no, err)
		}
		key := strings.ToLower(t.get(i, "robot"))
		byRobot[key] = append(byRobot[key], line{no, in})
		res.Rows++
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.Update(func(tx *store.Tx) error {
		for code, lines := range byRobot {
			r, err := s.robotByCode(tx, code)
			if err != nil {
				return fault.Invalid("file", "Line %d: there is no robot %q in use.", lines[0].no, code)
			}
			sort.SliceStable(lines, func(i, j int) bool { return lines[i].in.End.Before(lines[j].in.End) })
			b := s.openBatch(tx, r, lines[0].in.End.Add(-10*time.Hour))
			for _, l := range lines {
				added, err := s.add(tx, b, l.in, true)
				if err != nil {
					return fault.Invalid("file", "Line %d: %v", l.no, err)
				}
				if added {
					res.Added++
				} else {
					res.Skipped++
				}
			}
			if err := s.closeBatch(tx, b); err != nil {
				return err
			}
		}
		return s.log.Add(tx, actor, "imported cycles", "robot", 0, fmt.Sprintf("%d of %d lines", res.Added, res.Rows))
	})
	return res, err
}

// ImportFaults stores the faults of a file, all or none.
func (s *Service) ImportFaults(actor, text string) (res ImportResult, err error) {
	t, err := readTable(text, []string{"robot", "start", "end", "code"}, "text", "program")
	if err != nil {
		return res, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.Update(func(tx *store.Tx) error {
		for i := range t.rows {
			no := t.no(i)
			r, err := s.robotByCode(tx, t.get(i, "robot"))
			if err != nil {
				return fault.Invalid("file", "Line %d: there is no robot %q in use.", no, t.get(i, "robot"))
			}
			in := FaultIn{Code: t.get(i, "code"), Text: t.get(i, "text"), Program: t.get(i, "program")}
			var ok1, ok2 bool
			in.At, ok1 = parseTime(t.get(i, "start"))
			in.Cleared, ok2 = parseTime(t.get(i, "end"))
			if !ok1 || !ok2 {
				return fault.Invalid("file", "Line %d: start and end must be times such as 2026-12-31 06:00:00.", no)
			}
			_, result, err := s.addFault(tx, r, in)
			if err != nil {
				return fault.Invalid("file", "Line %d: %v", no, err)
			}
			res.Rows++
			if result == FaultNew {
				res.Added++
			} else {
				res.Skipped++
			}
		}
		return s.log.Add(tx, actor, "imported faults", "fault", 0, fmt.Sprintf("%d of %d lines", res.Added, res.Rows))
	})
	return res, err
}
