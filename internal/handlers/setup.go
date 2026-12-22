package handlers

import (
	"math"
	"strconv"
	"strings"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/domain"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/web"
)

type listData[T any] struct {
	Q     string
	Rows  []T
	Pager web.Pager
}

// list filters records by ?q= and cuts them to one page.
func list[T any](c *web.Ctx, all []T, perPage int, text func(T) string) listData[T] {
	d := listData[T]{Q: c.Query("q")}
	q := strings.ToLower(d.Q)
	for _, x := range all {
		if strings.Contains(strings.ToLower(text(x)), q) {
			d.Rows = append(d.Rows, x)
		}
	}
	d.Rows, d.Pager = web.Paginate(c, d.Rows, perPage)
	return d
}

// saved finishes a form: it goes on to path, or shows the errors again.
func saved(c *web.Ctx, f *web.Form, err error, path, text string) (done bool, _ error) {
	if err == nil {
		return true, c.Redirect(path, "ok", text)
	}
	if f.Absorb(err) {
		return false, nil
	}
	return true, err
}

// --- robots ---

type robotRow struct {
	domain.Robot
	Cell domain.Cell
}

func (h *handler) robotList(c *web.Ctx) error {
	robots, err := h.svc.Robots(false)
	if err != nil {
		return err
	}
	cells, err := h.svc.Cells()
	if err != nil {
		return err
	}
	byID := map[int64]domain.Cell{}
	for _, x := range cells {
		byID[x.ID] = x
	}
	rows := make([]robotRow, 0, len(robots))
	for _, r := range robots {
		rows = append(rows, robotRow{r, byID[r.CellID]})
	}
	return c.Render("robots", "Robots", list(c, rows, 50, func(r robotRow) string {
		return r.Label() + " " + r.Type() + " " + r.Serial + " " + r.Cell.Label()
	}))
}

type robotForm struct {
	F     *web.Form
	ID    int64
	Cells []web.Option
}

func (h *handler) robotNew(c *web.Ctx) error {
	cells, err := h.cellOptions()
	if err != nil {
		return err
	}
	return c.Render("robot_form", "Add robot", robotForm{web.NewForm(map[string]string{"idle_min": "10"}), 0, cells})
}

func (h *handler) robotEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	r, err := h.svc.Robot(id)
	if err != nil {
		return err
	}
	cells, err := h.cellOptions()
	if err != nil {
		return err
	}
	return c.Render("robot_form", "Edit "+r.Code, robotForm{web.NewForm(map[string]string{"version": web.IDString(r.Version), "code": r.Code, "name": r.Name,
		"cell_id": web.IDString(r.CellID), "maker": r.Maker, "model": r.Model, "serial": r.Serial, "idle_min": strconv.FormatInt(r.IdleMin, 10),
		"active": web.Checked(r.Active)}), id, cells})
}

func (h *handler) robotSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	r := domain.Robot{
		Code:    f.Text("code", "Code", 30, true),
		Name:    f.Text("name", "Name", 80, false),
		CellID:  f.ID("cell_id", "Cell", true),
		Maker:   f.Text("maker", "Maker", 60, false),
		Model:   f.Text("model", "Model", 60, false),
		Serial:  f.Text("serial", "Serial number", 60, false),
		IdleMin: f.Int("idle_min", "Minutes without a cycle", 1, 1440, true),
		Active:  f.Bool("active"),
	}
	r.ID, r.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		saveID, err := h.svc.SaveRobot(c.Actor(), r)
		if done, err := saved(c, f, err, "/robots/"+web.IDString(saveID), "Robot saved."); done {
			return err
		}
	}
	cells, err := h.cellOptions()
	if err != nil {
		return err
	}
	return c.RenderInvalid("robot_form", "Robot", robotForm{f, id, cells})
}

// trend draws the median of every day, with the 90% line above it.
type trend struct {
	W, H      float64
	Median    string
	P90       string
	Dots      []spark
	Ticks     []tick // left side
	First     string
	Last      string
	Reference float64
	HasRef    bool
}

func newTrend(v domain.RobotView) *trend {
	if len(v.Days) == 0 {
		return nil
	}
	t := &trend{W: 800, H: 220, First: v.Days[0].Day.Format("2 Jan"), Last: v.Days[len(v.Days)-1].Day.Format("2 Jan")}
	low, high := math.Inf(1), 0.0
	for _, d := range v.Days {
		low, high = min(low, d.Median()), max(high, d.P90())
	}
	if v.HasRef {
		low, high = min(low, v.Reference.Median), max(high, v.Reference.Median)
	}
	gap := step(max(high-low, high*.02) / 4)
	low, high = math.Floor(low/gap)*gap, math.Ceil(high/gap+.01)*gap
	y := func(s float64) float64 { return t.H - (s-low)/(high-low)*t.H }
	for s := low; s <= high+gap/2; s += gap {
		t.Ticks = append(t.Ticks, tick{y(s), rounded(s, 3)})
	}
	first, last := v.Days[0].Day, v.Days[len(v.Days)-1].Day
	span := last.Sub(first).Hours()
	var median, p90 []string
	for _, d := range v.Days {
		x := t.W / 2
		if span > 0 {
			x = d.Day.Sub(first).Hours() / span * t.W
		}
		m, p := y(d.Median()), y(d.P90())
		median = append(median, rounded(x, 1)+","+rounded(m, 1))
		p90 = append(p90, rounded(x, 1)+","+rounded(p, 1))
		t.Dots = append(t.Dots, spark{X: x, Y: m, Title: d.Day.Format("2 Jan") + ": median " + rounded(d.Median(), 2) + " s, " + strconv.Itoa(d.N) + " cycles"})
	}
	t.Median, t.P90 = strings.Join(median, " "), strings.Join(p90, " ")
	if v.HasRef {
		t.Reference, t.HasRef = y(v.Reference.Median), true
	}
	return t
}

func (h *handler) robotShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := queryForm(c, "from", "to", "program")
	from, to := period(f, 30)
	v, err := h.svc.RobotDetail(id, f.ID("program", "Program", false), from, to)
	if err != nil {
		return err
	}
	f.Values.Set("program", web.IDString(v.Program.ID))
	programs, err := h.programOptions(false)
	if err != nil {
		return err
	}
	history, err := h.svc.History("robot", id)
	if err != nil {
		return err
	}
	return c.Render("robot", v.Robot.Label(), struct {
		F        *web.Form
		V        domain.RobotView
		Sparks   []spark
		Trend    *trend
		Programs []web.Option
		History  any
	}{f, v, sparks(v.Bars), newTrend(v), programs, history})
}

func (h *handler) robotReference(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	program := f.ID("program", "Program", true)
	from, to := period(f, 7)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.SetReference(c.Actor(), id, program, from, to); err != nil {
		return err
	}
	return c.Redirect("/robots/"+web.IDString(id)+"?program="+web.IDString(program), "ok", "Reference saved. You get a note on the live page when the robot becomes slower.")
}

// --- programs ---

func (h *handler) programList(c *web.Ctx) error {
	all, err := h.svc.Programs(false)
	if err != nil {
		return err
	}
	return c.Render("programs", "Programs", list(c, all, 50, domain.Program.Label))
}

type codeForm struct {
	F          *web.Form
	ID         int64
	Categories []web.Option
}

func (h *handler) programNew(c *web.Ctx) error {
	return c.Render("program_form", "Add program", codeForm{F: web.NewForm(nil)})
}

func (h *handler) programEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := h.svc.Program(id)
	if err != nil {
		return err
	}
	return c.Render("program_form", "Edit "+p.Code, codeForm{F: web.NewForm(map[string]string{"version": web.IDString(p.Version), "code": p.Code, "name": p.Name,
		"target": web.FormatFloat(p.Target), "active": web.Checked(p.Active)}), ID: id})
}

func (h *handler) programSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	p := domain.Program{Code: f.Text("code", "Code", 40, true), Name: f.Text("name", "Name", 80, false),
		Target: f.Float("target", "Target", 0, 36000, false), Active: f.Bool("active")}
	p.ID, p.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		if done, err := saved(c, f, h.svc.SaveProgram(c.Actor(), p), "/programs", "Program saved."); done {
			return err
		}
	}
	return c.RenderInvalid("program_form", "Program", codeForm{F: f, ID: id})
}

// --- fault codes ---

func (h *handler) codeList(c *web.Ctx) error {
	all, err := h.svc.Codes()
	if err != nil {
		return err
	}
	return c.Render("codes", "Fault codes", list(c, all, 50, func(x domain.Code) string { return x.Label() + " " + x.CategoryText() + " " + x.Remedy }))
}

func (h *handler) codeNew(c *web.Ctx) error {
	return c.Render("code_form", "Add fault code", codeForm{web.NewForm(nil), 0, categoryOptions})
}

func (h *handler) codeEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.CodeByID(id)
	if err != nil {
		return err
	}
	return c.Render("code_form", "Edit "+x.Code, codeForm{web.NewForm(map[string]string{"version": web.IDString(x.Version), "code": x.Code, "text": x.Text,
		"category": x.Category, "remedy": x.Remedy}), id, categoryOptions})
}

func (h *handler) codeSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Code{Code: f.Text("code", "Code", 40, true), Text: f.Text("text", "Text", 200, false),
		Category: f.Choice("category", "Category", categoryOptions, false), Remedy: f.Text("remedy", "What to do", 2000, false)}
	x.ID, x.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		if done, err := saved(c, f, h.svc.SaveCode(c.Actor(), x), "/codes", "Fault code saved."); done {
			return err
		}
	}
	return c.RenderInvalid("code_form", "Fault code", codeForm{f, id, categoryOptions})
}

// --- cells ---

func (h *handler) cellList(c *web.Ctx) error {
	all, err := h.svc.Cells()
	if err != nil {
		return err
	}
	return c.Render("cells", "Cells", list(c, all, 50, func(x domain.Cell) string { return x.Label() + " " + x.Area }))
}

func (h *handler) cellNew(c *web.Ctx) error {
	return c.Render("cell_form", "Add cell", codeForm{F: web.NewForm(nil)})
}

func (h *handler) cellEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	all, err := h.svc.Cells()
	if err != nil {
		return err
	}
	for _, x := range all {
		if x.ID == id {
			return c.Render("cell_form", "Edit "+x.Code, codeForm{F: web.NewForm(map[string]string{"version": web.IDString(x.Version), "code": x.Code, "name": x.Name, "area": x.Area}), ID: id})
		}
	}
	return errNotFound
}

func (h *handler) cellSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Cell{Code: f.Text("code", "Code", 30, true), Name: f.Text("name", "Name", 80, false), Area: f.Text("area", "Area", 80, false)}
	x.ID, x.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		if done, err := saved(c, f, h.svc.SaveCell(c.Actor(), x), "/cells", "Cell saved."); done {
			return err
		}
	}
	return c.RenderInvalid("cell_form", "Cell", codeForm{F: f, ID: id})
}

func (h *handler) cellDelete(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.DeleteCell(c.Actor(), id); err != nil {
		return err
	}
	return c.Redirect("/cells", "ok", "Cell deleted.")
}

// --- settings ---

func (h *handler) settingsForm(c *web.Ctx) error {
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	n := func(x int64) string { return strconv.FormatInt(x, 10) }
	return c.Render("settings", "Settings", codeForm{F: web.NewForm(map[string]string{"site": v.Site, "min_cycles": n(v.MinCycles), "drift_pct": web.FormatFloat(v.DriftPct),
		"drift_days": n(v.DriftDays), "repeat": n(v.Repeat), "short_stop": n(v.ShortStop), "keep_days": n(v.KeepDays), "auto_add": web.Checked(v.AutoAdd)})})
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{
		Site:      f.Text("site", "Site name", 80, false),
		MinCycles: f.Int("min_cycles", "Fewest cycles", 1, 100000, true),
		DriftPct:  f.Float("drift_pct", "Slower than the reference", 0.5, 100, true),
		DriftDays: f.Int("drift_days", "Days", 1, 30, true),
		Repeat:    f.Int("repeat", "Repeated fault", 2, 1000, true),
		ShortStop: f.Int("short_stop", "Short stop", 1, 3600, true),
		KeepDays:  f.Int("keep_days", "History", 30, 3650, true),
		AutoAdd:   f.Bool("auto_add"),
	}
	if f.OK() {
		if done, err := saved(c, f, h.svc.SaveSettings(c.Actor(), v), "/settings", "Settings saved."); done {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", codeForm{F: f})
}
