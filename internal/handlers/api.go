package handlers

import (
	"math"
	"net/http"
	"strings"
	"time"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/domain"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/auth"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/fault"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/store"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/web"
)

var errNotFound = store.ErrNotFound

func (h *handler) registerAPI(app *web.App) {
	app.API("POST /api/v1/cycles", auth.Operator, h.apiCycle)
	app.API("POST /api/v1/faults", auth.Operator, h.apiFault)
	app.API("POST /api/v1/faults/clear", auth.Operator, h.apiClear)
	app.API("GET /api/v1/robots", auth.Viewer, h.apiRobots)
	app.API("GET /api/v1/compare", auth.Viewer, h.apiCompare)
}

// apiCycle receives one finished cycle.
func (h *handler) apiCycle(c *web.Ctx) error {
	var in struct {
		Robot    string    `json:"robot"`
		Program  string    `json:"program"`
		Seconds  *float64  `json:"seconds"`
		Wait     float64   `json:"wait"`
		Override int64     `json:"override"`
		Result   string    `json:"result"`
		At       time.Time `json:"at"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if in.Seconds == nil {
		return fault.Invalid("seconds", "seconds is missing.")
	}
	x := domain.CycleIn{Program: in.Program, End: in.At, Seconds: *in.Seconds, Wait: in.Wait, Override: in.Override}
	switch strings.ToLower(in.Result) {
	case "", "ok":
	case "nok":
		x.NOK = true
	default:
		return fault.Invalid("result", "result must be ok or nok.")
	}
	added, err := h.svc.Cycle(in.Robot, x)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"robot": in.Robot, "added": added})
}

// apiFault receives the start of a fault, or a whole fault with its end.
func (h *handler) apiFault(c *web.Ctx) error {
	var in struct {
		Robot   string    `json:"robot"`
		Code    string    `json:"code"`
		Text    string    `json:"text"`
		Program string    `json:"program"`
		At      time.Time `json:"at"`
		Cleared time.Time `json:"cleared_at"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	id, result, err := h.svc.Fault(in.Robot, domain.FaultIn{Code: in.Code, Text: in.Text, Program: in.Program, At: in.At, Cleared: in.Cleared})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"robot": in.Robot, "fault_id": id, "result": result})
}

func (h *handler) apiClear(c *web.Ctx) error {
	var in struct {
		Robot string    `json:"robot"`
		At    time.Time `json:"at"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	cleared, err := h.svc.Clear(in.Robot, in.At)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"robot": in.Robot, "cleared": cleared})
}

func optional(v float64, known bool) *float64 {
	if !known {
		return nil
	}
	v = math.Round(v*1000)/1000 + 0
	return &v
}

// apiRobots returns the present state of every robot in use.
func (h *handler) apiRobots(c *web.Ctx) error {
	b, err := h.svc.Board(0)
	if err != nil {
		return err
	}
	type row struct {
		Robot   string     `json:"robot"`
		Cell    string     `json:"cell"`
		State   string     `json:"state"`
		Since   *time.Time `json:"since"`
		Program string     `json:"program"`
		Last    *float64   `json:"last_cycle_s"`
		Fault   string     `json:"fault,omitempty"`
		Cycles  int        `json:"cycles_today"`
		Faults  int        `json:"faults_today"`
	}
	out := make([]row, 0, len(b.Tiles))
	for _, t := range b.Tiles {
		r := row{Robot: t.Robot.Code, Cell: t.Cell.Code, State: t.State, Program: t.Program.Code, Last: optional(t.Last.Seconds, len(t.Bars) > 0),
			Fault: t.Fault.Code.Label(), Cycles: t.Today.N, Faults: t.Today.Faults}
		if !t.Since.IsZero() {
			since := t.Since
			r.Since = &since
		}
		out = append(out, r)
	}
	return c.JSON(http.StatusOK, map[string]any{"robots": out})
}

// apiCompare returns the comparison of robots on one program. Both days are
// included.
func (h *handler) apiCompare(c *web.Ctx) error {
	f := queryForm(c, "from", "to")
	from, to := period(f, 7)
	if !f.OK() {
		return formFault(f)
	}
	code := c.Query("program")
	programs, err := h.svc.Programs(false)
	if err != nil {
		return err
	}
	var id int64
	for _, p := range programs {
		if strings.EqualFold(p.Code, code) {
			id = p.ID
		}
	}
	if id == 0 {
		return fault.Invalid("program", "Name a program that exists, for example ?program=WELD-12.")
	}
	d, err := h.svc.Compare(domain.Filter{From: from, To: to, ProgramID: id})
	if err != nil {
		return err
	}
	type row struct {
		Robot        string   `json:"robot"`
		Cycles       int      `json:"cycles"`
		Median       *float64 `json:"median_s"`
		P90          *float64 `json:"p90_s"`
		Behind       *float64 `json:"slower_than_best_percent"` // null when not compared
		LostHours    *float64 `json:"lost_hours"`
		Faults       int      `json:"faults"`
		PerThousand  *float64 `json:"faults_per_1000_cycles"`
		Availability *float64 `json:"technical_availability_percent"`
	}
	out := make([]row, 0, len(d.Rows))
	for _, r := range d.Rows {
		out = append(out, row{r.Robot.Code, r.N, optional(r.Median(), r.Timed() > 0), optional(r.P90(), r.Timed() > 0), optional(r.Behind, r.Compared),
			optional(r.Lost.Hours(), r.Compared), r.Faults, optional(r.PerThousand(), r.N > 0), optional(r.Availability(), r.Run > 0 || r.Down > 0)})
	}
	return c.JSON(http.StatusOK, map[string]any{"program": d.Program.Code, "from": f.Get("from"), "to": f.Get("to"), "robots": out})
}
