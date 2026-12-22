package domain

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/audit"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/fault"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/store"
)

// Service is the entry point to all operations.
type Service struct {
	db         *store.DB
	log        *audit.Log
	settings   *store.Table[Settings, *Settings]
	cells      *store.Table[Cell, *Cell]
	robots     *store.Table[Robot, *Robot]
	programs   *store.Table[Program, *Program]
	recents    *store.Table[Recent, *Recent]
	buckets    *store.Table[Bucket, *Bucket]
	faults     *store.Table[Fault, *Fault]
	codes      *store.Table[Code, *Code]
	references *store.Table[Reference, *Reference]
	fixes      *store.Table[Fix, *Fix]

	// mu serialises cycles and faults. Lock it before opening a transaction,
	// never inside one. It guards the two maps, which only save a search.
	mu       sync.Mutex
	recentID map[int64]int64 // by robot
	bucketID map[int64]int64 // last used bucket by robot
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db:         db,
		log:        log,
		settings:   store.NewTable[Settings](db, "settings"),
		cells:      store.NewTable[Cell](db, "cells"),
		robots:     store.NewTable[Robot](db, "robots"),
		programs:   store.NewTable[Program](db, "programs"),
		recents:    store.NewTable[Recent](db, "recent_cycles"),
		buckets:    store.NewTable[Bucket](db, "buckets"),
		faults:     store.NewTable[Fault](db, "faults"),
		codes:      store.NewTable[Code](db, "codes"),
		references: store.NewTable[Reference](db, "references"),
		fixes:      store.NewTable[Fix](db, "fixes"),
		recentID:   map[int64]int64{},
		bucketID:   map[int64]int64{},
	}
}

// Start deletes old history once an hour until ctx ends.
func (s *Service) Start(ctx context.Context, log *slog.Logger) {
	go func() {
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			if n, err := s.Purge(); err != nil {
				log.Error("delete old history", "error", err)
			} else if n > 0 {
				log.Info("deleted old history", "records", n)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

// Purge deletes hours and faults that are older than the retention time, in
// portions so that robots are not held up.
func (s *Service) Purge() (n int, err error) {
	const portion = 2000
	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.db.Update(func(tx *store.Tx) error {
		limit := time.Now().AddDate(0, 0, -int(s.rules(tx).KeepDays))
		for _, b := range s.buckets.List(tx, func(b Bucket) bool { return b.Hour.Before(limit) }) {
			if n >= portion {
				return nil
			}
			if err := s.buckets.Delete(tx, b.ID); err != nil {
				return err
			}
			n++
		}
		for _, f := range s.faults.List(tx, func(f Fault) bool { return !f.Open() && f.ClearedAt.Before(limit) }) {
			if n >= portion {
				return nil
			}
			if err := s.faults.Delete(tx, f.ID); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return nil
		}
		return s.log.Add(tx, "system", "deleted", "history", 0, fmt.Sprintf("%d records older than %s", n, limit.Format(dayFormat)))
	})
	return n, err
}

func (s *Service) rules(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return defaults()
}

// Settings returns the site rules.
func (s *Service) Settings() (v Settings, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		v = s.rules(tx)
		return nil
	})
	return v, err
}

// SaveSettings replaces the site rules.
func (s *Service) SaveSettings(actor string, v Settings) error {
	return s.db.Update(func(tx *store.Tx) error {
		old, exists := s.settings.First(tx, nil)
		var err error
		if exists {
			v.Meta = old.Meta
			err = s.settings.Update(tx, &v)
		} else {
			err = s.settings.Insert(tx, &v)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", v.ID, fmt.Sprintf("drift %v%% over %d days, repeat %d, history %d days", v.DriftPct, v.DriftDays, v.Repeat, v.KeepDays))
	})
}

func changed(old store.Meta, version int64) error {
	if old.Version != version {
		return fault.Invalid("version", "Someone else changed this record. Reload the page and try again.")
	}
	return nil
}

func byLabel[T interface{ Label() string }](list []T) []T {
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Label()) < strings.ToLower(list[j].Label()) })
	return list
}

// save inserts or updates a record with the usual checks. dup must say
// whether another record has the same code.
func save[T any, P store.Row[T]](s *Service, tx *store.Tx, t *store.Table[T, P], v *T, dup func(T) bool, actor, entity, code, detail string) error {
	m := P(v).GetMeta()
	if _, taken := t.First(tx, func(x T) bool { return P(&x).GetMeta().ID != m.ID && dup(x) }); taken {
		return fault.Invalid("code", "%s already exists.", code)
	}
	if m.ID == 0 {
		if err := t.Insert(tx, v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "created", entity, m.ID, detail)
	}
	old, err := t.Get(tx, m.ID)
	if err != nil {
		return err
	}
	if err := changed(*P(&old).GetMeta(), m.Version); err != nil {
		return err
	}
	if err := t.Update(tx, v); err != nil {
		return err
	}
	return s.log.Add(tx, actor, "changed", entity, m.ID, detail)
}

// SaveCell adds a cell when its ID is zero and changes it otherwise.
func (s *Service) SaveCell(actor string, v Cell) error {
	return s.db.Update(func(tx *store.Tx) error {
		return save(s, tx, s.cells, &v, func(x Cell) bool { return same(x.Code, v.Code) }, actor, "cell", v.Code, v.Label())
	})
}

// DeleteCell removes a cell without robots.
func (s *Service) DeleteCell(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.cells.Get(tx, id)
		if err != nil {
			return err
		}
		if r, used := s.robots.First(tx, func(r Robot) bool { return r.CellID == id }); used {
			return fault.Invalid("", "Robot %s belongs to this cell. Move it first.", r.Code)
		}
		if err := s.cells.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "deleted", "cell", id, v.Label())
	})
}

// Cells lists cells by code.
func (s *Service) Cells() (out []Cell, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = byLabel(s.cells.List(tx, nil))
		return nil
	})
	return out, err
}

// SaveRobot adds a robot when its ID is zero and changes it otherwise.
func (s *Service) SaveRobot(actor string, v Robot) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if _, err := s.cells.Get(tx, v.CellID); err != nil {
			return fault.Invalid("cell_id", "Choose the cell of the robot.")
		}
		if v.ID == 0 {
			v.Active = true
		}
		return save(s, tx, s.robots, &v, func(x Robot) bool { return same(x.Code, v.Code) }, actor, "robot", v.Code, fmt.Sprintf("%s, %s, in use %v", v.Label(), v.Type(), v.Active))
	})
	return v.ID, err
}

// Robots lists robots by code.
func (s *Service) Robots(activeOnly bool) (out []Robot, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = byLabel(s.robots.List(tx, func(r Robot) bool { return !activeOnly || r.Active }))
		return nil
	})
	return out, err
}

// Robot returns one robot.
func (s *Service) Robot(id int64) (v Robot, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		v, err = s.robots.Get(tx, id)
		return err
	})
	return v, err
}

// SaveProgram adds a program when its ID is zero and changes it otherwise.
func (s *Service) SaveProgram(actor string, v Program) error {
	return s.db.Update(func(tx *store.Tx) error {
		if v.ID == 0 {
			v.Active = true
		}
		return save(s, tx, s.programs, &v, func(x Program) bool { return same(x.Code, v.Code) }, actor, "program", v.Code, fmt.Sprintf("%s, target %v s", v.Label(), v.Target))
	})
}

// Programs lists programs by code.
func (s *Service) Programs(activeOnly bool) (out []Program, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = byLabel(s.programs.List(tx, func(p Program) bool { return !activeOnly || p.Active }))
		return nil
	})
	return out, err
}

// Program returns one program.
func (s *Service) Program(id int64) (v Program, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		v, err = s.programs.Get(tx, id)
		return err
	})
	return v, err
}

// SaveCode adds a fault code when its ID is zero and changes it otherwise.
func (s *Service) SaveCode(actor string, v Code) error {
	return s.db.Update(func(tx *store.Tx) error {
		return save(s, tx, s.codes, &v, func(x Code) bool { return same(x.Code, v.Code) }, actor, "code", v.Code, v.Label()+", "+v.CategoryText())
	})
}

// Codes lists fault codes.
func (s *Service) Codes() (out []Code, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = byLabel(s.codes.List(tx, nil))
		return nil
	})
	return out, err
}

// CodeByID returns one fault code.
func (s *Service) CodeByID(id int64) (v Code, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		v, err = s.codes.Get(tx, id)
		return err
	})
	return v, err
}

// SetReference freezes the median of the last days as the normal cycle time.
func (s *Service) SetReference(actor string, robotID, programID int64, from, to time.Time) error {
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.robots.Get(tx, robotID)
		if err != nil {
			return err
		}
		p, err := s.programs.Get(tx, programID)
		if err != nil {
			return err
		}
		rules := s.rules(tx)
		var sum Stats
		for _, b := range s.buckets.List(tx, func(b Bucket) bool {
			return b.RobotID == robotID && b.ProgramID == programID && !b.Hour.Before(from) && b.Hour.Before(to)
		}) {
			sum.merge(b.Stats)
		}
		if int64(sum.Timed()) < rules.MinCycles {
			return fault.Invalid("", "A reference needs at least %d undisturbed cycles. This period has %d.", rules.MinCycles, sum.Timed())
		}
		v := Reference{RobotID: robotID, ProgramID: programID, Median: round(sum.Median(), 3), N: sum.Timed(),
			From: from.Format(dayFormat), To: to.AddDate(0, 0, -1).Format(dayFormat), By: actor}
		if err := s.references.Insert(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "set reference", "robot", robotID, fmt.Sprintf("%s, %s: %v s from %d cycles", r.Code, p.Code, v.Median, v.N))
	})
}

// refKey names a robot with a program.
type refKey struct{ robot, program int64 }

// latestReferences returns the newest reference of every robot and program.
func (s *Service) latestReferences(tx *store.Tx) map[refKey]Reference {
	out := map[refKey]Reference{}
	for _, r := range s.references.List(tx, nil) {
		out[refKey{r.RobotID, r.ProgramID}] = r
	}
	return out
}

// SaveFix adds a fix when its ID is zero and changes it otherwise.
func (s *Service) SaveFix(actor string, v Fix) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		c, err := s.codes.Get(tx, v.CodeID)
		if err != nil {
			return fault.Invalid("code_id", "Choose the fault code that the fix is meant for.")
		}
		if v.RobotID != 0 {
			if _, err := s.robots.Get(tx, v.RobotID); err != nil {
				return fault.Invalid("robot_id", "This robot does not exist.")
			}
		}
		if v.ID == 0 {
			v.State = FixOpen
			if err := s.fixes.Insert(tx, &v); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "fix", v.ID, v.Title+", against "+c.Code)
		}
		old, err := s.fixes.Get(tx, v.ID)
		if err != nil {
			return err
		}
		if err := changed(old.Meta, v.Version); err != nil {
			return err
		}
		if old.State != FixOpen {
			return fault.Invalid("", "Only an open fix can be changed. Its effect is already being measured.")
		}
		v.State, v.DoneAt, v.Tries = old.State, old.DoneAt, old.Tries
		if err := s.fixes.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "fix", v.ID, v.Title)
	})
	return v.ID, err
}

func (s *Service) moveFix(actor string, id int64, from, action string, change func(f *Fix) (string, error)) error {
	return s.db.Update(func(tx *store.Tx) error {
		f, err := s.fixes.Get(tx, id)
		if err != nil {
			return err
		}
		if f.State != from {
			return fault.Invalid("", "This is not possible while the fix is in the state %q.", f.StateText())
		}
		detail, err := change(&f)
		if err != nil {
			return err
		}
		if err := s.fixes.Update(tx, &f); err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "fix", id, detail)
	})
}

// FinishFix records when the fix was carried out. From then on the fault rate
// is compared with the time before.
func (s *Service) FinishFix(actor string, id int64, at time.Time) error {
	if err := checkTime(at); err != nil {
		return err
	}
	return s.moveFix(actor, id, FixOpen, "carried out", func(f *Fix) (string, error) {
		f.State, f.DoneAt = FixDone, at.UTC()
		return at.Local().Format("2006-01-02 15:04"), nil
	})
}

// JudgeFix closes a fix that worked, or opens it again.
func (s *Service) JudgeFix(actor string, id int64, worked bool, note string) error {
	if strings.TrimSpace(note) == "" {
		return fault.Invalid("", "Say how you came to this result.")
	}
	action := "did not work"
	if worked {
		action = "worked"
	}
	return s.moveFix(actor, id, FixDone, action, func(f *Fix) (string, error) {
		if worked {
			f.State = FixWorked
		} else {
			f.State, f.DoneAt = FixOpen, time.Time{}
			f.Tries++
		}
		return note, nil
	})
}

// History returns the audit entries of one record, newest first.
func (s *Service) History(entity string, id int64) (out []audit.Entry, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		out = s.log.For(tx, entity, id)
		return nil
	})
	if len(out) > 20 {
		out = out[:20]
	}
	return out, err
}
