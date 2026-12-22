package domain

import (
	"math"
	"math/rand"
	"sort"
	"testing"
	"time"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/audit"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/store"
)

func near(t *testing.T, what string, got, want, tolerance float64) {
	t.Helper()
	if math.Abs(got-want) > tolerance {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestQuantiles(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	var s Stats
	var all []float64
	for i := 0; i < 3000; i++ {
		v := 40 + random.ExpFloat64()*4
		all = append(all, v)
		s.addCycle(Cycle{Seconds: v + 2, Wait: 2, Override: 100}, 0)
	}
	sort.Float64s(all)
	near(t, "median", s.Median(), all[1500], all[1500]*.003)
	near(t, "P90", s.P90(), all[2700], all[2700]*.003)
	near(t, "smallest", s.Quantile(0), all[0], all[0]*.003)
	near(t, "waiting", s.MeanWait(), 2, 1e-9)

	var one Stats
	one.addCycle(Cycle{Seconds: 12.5, Override: 100}, 0)
	near(t, "one cycle", one.Median(), 12.5, 1e-9)
	if (Stats{}).Median() != 0 {
		t.Error("no cycles must give no median")
	}
}

func TestMergeKeepsSourcesApart(t *testing.T) {
	var a, b, sum Stats
	a.addCycle(Cycle{Seconds: 10, Override: 100}, 0)
	b.addCycle(Cycle{Seconds: 20, Override: 50, NOK: true}, 0)
	b.addCycle(Cycle{Seconds: 500, Override: 100, Broken: true}, 480*time.Second)
	sum.merge(a)
	sum.merge(b)
	if a.N != 1 || len(a.Hist) != 1 {
		t.Error("merge changed its source")
	}
	if sum.N != 3 || sum.Timed() != 2 || sum.NOK != 1 || sum.Slow != 1 {
		t.Errorf("wrong counts: %+v", sum)
	}
	near(t, "minimum", sum.Min, 10, 0)
	near(t, "maximum", sum.Max, 20, 0)
	near(t, "running", sum.Run, 50, 1e-9)
}

type site struct {
	*Service
	t     *testing.T
	robot int64
	start time.Time
}

func newSite(t *testing.T) site {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := New(db, audit.New(db))
	if err := db.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := s.SaveCell("test", Cell{Code: "C1"}); err != nil {
		t.Fatal(err)
	}
	id, err := s.SaveRobot("test", Robot{Code: "R1", CellID: 1, IdleMin: 10})
	if err != nil {
		t.Fatal(err)
	}
	return site{s, t, id, time.Now().Add(-3 * time.Hour).Truncate(time.Second)}
}

// cycle sends a cycle that ends at a second after the start of the test.
func (s site) cycle(end int, seconds float64) {
	s.t.Helper()
	added, err := s.Cycle("R1", CycleIn{Program: "P1", End: s.start.Add(time.Duration(end) * time.Second), Seconds: seconds})
	if err != nil || !added {
		s.t.Fatalf("cycle at %d: added %v, %v", end, added, err)
	}
}

func (s site) fault(at, cleared int, code string) string {
	s.t.Helper()
	in := FaultIn{Code: code, At: s.start.Add(time.Duration(at) * time.Second)}
	if cleared > 0 {
		in.Cleared = s.start.Add(time.Duration(cleared) * time.Second)
	}
	_, result, err := s.Fault("r1", in)
	if err != nil {
		s.t.Fatal(err)
	}
	return result
}

func (s site) figures() Figures {
	s.t.Helper()
	c, err := s.Compare(Filter{From: s.start.Add(-24 * time.Hour), To: time.Now().Add(time.Hour)})
	if err != nil {
		s.t.Fatal(err)
	}
	return c.Total
}

func TestFaultInsideCycle(t *testing.T) {
	s := newSite(t)
	s.cycle(100, 60)
	s.fault(130, 190, "SRVO-1")
	s.cycle(260, 150) // 110 to 260 with 60 seconds of fault
	f := s.figures()
	if f.N != 2 || f.Broken != 1 || f.Faults != 1 || f.Down != time.Minute {
		t.Errorf("wrong figures: %+v", f)
	}
	near(t, "running", f.Run, 150, 1e-6)
	near(t, "median without the interrupted cycle", f.Median(), 60, 1e-6)
	near(t, "availability", f.Availability(), 150.0/210*100, 1e-6)
}

func TestCycleClearsFault(t *testing.T) {
	s := newSite(t)
	s.cycle(100, 60)
	s.fault(110, 0, "GRIP-7")
	if got := s.fault(115, 0, "GRIP-8"); got != FaultFollowed {
		t.Errorf("an alarm on a stopped robot is %s", got)
	}
	if got := s.fault(110, 0, "GRIP-7"); got != FaultRepeated {
		t.Errorf("the same alarm again is %s", got)
	}
	s.cycle(400, 60) // starts at 340, so the fault lasted 230 s
	f := s.figures()
	if f.Faults != 1 || f.Down != 230*time.Second || f.Broken != 0 {
		t.Errorf("wrong figures: %+v", f)
	}
}

func TestLateFaultsDoNotOverlap(t *testing.T) {
	s := newSite(t)
	s.fault(200, 300, "B")
	s.fault(100, 250, "A") // arrives later and would cover a part of B twice
	if f := s.figures(); f.Faults != 2 || f.Down != 200*time.Second {
		t.Errorf("wrong figures: %d faults, %v", f.Faults, f.Down)
	}
}

func TestCycleOrder(t *testing.T) {
	s := newSite(t)
	s.cycle(100, 30)
	s.cycle(200, 30)
	in := CycleIn{Program: "p1", End: s.start.Add(200 * time.Second), Seconds: 30}
	if added, err := s.Cycle("R1", in); err != nil || added {
		t.Errorf("a repeated cycle: added %v, %v", added, err)
	}
	in.End = s.start.Add(150 * time.Second)
	if _, err := s.Cycle("R1", in); err == nil {
		t.Error("a cycle in the past was accepted")
	}
	for name, bad := range map[string]CycleIn{
		"future":   {Program: "P1", End: time.Now().Add(time.Hour), Seconds: 30},
		"wait":     {Program: "P1", End: time.Now(), Seconds: 30, Wait: 30},
		"override": {Program: "P1", End: time.Now(), Seconds: 30, Override: 120},
		"program":  {End: time.Now(), Seconds: 30},
		"NaN":      {Program: "P1", End: time.Now(), Seconds: math.NaN()},
	} {
		if _, err := s.Cycle("R1", bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if f := s.figures(); f.N != 2 {
		t.Errorf("%d cycles instead of 2", f.N)
	}
}

func TestCompare(t *testing.T) {
	s := newSite(t)
	if err := s.SaveSettings("test", Settings{MinCycles: 3, DriftPct: 5, DriftDays: 3, Repeat: 3, ShortStop: 60, KeepDays: 100, AutoAdd: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveRobot("test", Robot{Code: "R2", CellID: 1, IdleMin: 10}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		end := s.start.Add(time.Duration(i) * time.Minute)
		for robot, seconds := range map[string]float64{"R1": 40, "R2": 50} {
			if _, err := s.Cycle(robot, CycleIn{Program: "WELD", End: end, Seconds: seconds, Wait: 5}); err != nil {
				t.Fatal(err)
			}
		}
	}
	c, err := s.Compare(Filter{From: s.start.Add(-time.Hour), To: time.Now(), ProgramID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Rows) != 2 || !c.Rows[0].Best || c.Rows[0].Robot.Code != "R1" {
		t.Fatalf("wrong order: %+v", c.Rows)
	}
	near(t, "behind", c.Rows[1].Behind, 10.0/35*100, 1e-6)
	near(t, "lost", c.Rows[1].Lost.Seconds(), 40, 1e-6)
}

func TestPurge(t *testing.T) {
	s := newSite(t)
	old := time.Now().AddDate(-2, 0, 0)
	if _, err := s.Cycle("R1", CycleIn{Program: "P", End: old, Seconds: 30}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Fault("R1", FaultIn{Code: "X", At: old.Add(time.Minute), Cleared: old.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	s.cycle(10, 30)
	if n, err := s.Purge(); err != nil || n != 2 {
		t.Errorf("deleted %d records, %v", n, err)
	}
	if f := s.figures(); f.N != 1 {
		t.Errorf("%d cycles are left", f.N)
	}
}

func TestReadTable(t *testing.T) {
	names := []string{"robot", "end", "program", "seconds"}
	tab, err := readTable("\ufeffRobot;End;Program;Seconds;Wait\r\nR1;01.12.2026 06:00:00;P;41,5;\r\n", names, "wait")
	if err != nil {
		t.Fatal(err)
	}
	v, ok := tab.number(0, "seconds")
	w, empty := tab.number(0, "wait")
	if !ok || v != 41.5 || !empty || w != 0 || tab.no(0) != 2 {
		t.Errorf("read %v %v, %v %v", v, ok, w, empty)
	}
	if _, ok := parseTime(tab.get(0, "end")); !ok {
		t.Error("the time was not understood")
	}
	for _, bad := range []string{"", "robot,end\nR1,x", "robot,end,program,seconds\n"} {
		if _, err := readTable(bad, names); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if tab, err := readTable("R1,2026-12-01 06:00,P,40", names); err != nil || tab.no(0) != 1 {
		t.Errorf("without column names: %v", err)
	}
}
