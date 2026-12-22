package handlers

import (
	"fmt"
	"strings"
	"time"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/domain"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/web"
)

// pathID reads the optional record number of forms that add and edit.
func pathID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

// --- faults ---

type faultData struct {
	F          *web.Form
	Robots     []web.Option
	Codes      []web.Option
	Categories []web.Option
	Rows       []domain.FaultRow
	Pager      web.Pager
	Export     string
}

func (h *handler) faultPage(c *web.Ctx) (faultData, error) {
	d := faultData{F: queryForm(c, "from", "to", "robot", "code", "category", "q", "open"), Categories: categoryOptions, Export: "/faults.csv?" + c.R.URL.RawQuery}
	var err error
	if d.Robots, err = h.robotOptions(false); err != nil {
		return d, err
	}
	if d.Codes, err = h.codeOptions(); err != nil {
		return d, err
	}
	from, to := period(d.F, 14)
	d.Rows, err = h.svc.Faults(domain.FaultFilter{
		Filter: domain.Filter{From: from, To: to, RobotID: d.F.ID("robot", "Robot", false)},
		CodeID: d.F.ID("code", "Code", false), Category: d.F.Choice("category", "Category", categoryOptions, false),
		Text: d.F.Get("q"), OpenOnly: d.F.Bool("open")})
	return d, err
}

func (h *handler) faultList(c *web.Ctx) error {
	d, err := h.faultPage(c)
	if err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, d.Rows, 50)
	return c.Render("faults", "Fault log", d)
}

func (h *handler) faultCSV(c *web.Ctx) error {
	d, err := h.faultPage(c)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(d.Rows))
	for _, r := range d.Rows {
		end, counts := "", "yes"
		if !r.Open() {
			end = r.ClearedAt.Local().Format("2006-01-02 15:04:05")
		}
		if r.Void {
			counts = "no"
		}
		rows = append(rows, []string{r.Robot.Code, r.At.Local().Format("2006-01-02 15:04:05"), end, rounded(r.Length().Minutes(), 2), r.Code.Code, r.Code.Text,
			r.Code.CategoryText(), r.Program.Code, strings.Join(r.Also, " | "), r.Note, counts})
	}
	return c.CSV("faults.csv", []string{"robot", "start", "end", "minutes", "code", "text", "category", "program", "also", "note", "counts"}, rows)
}

func (h *handler) faultShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	r, err := h.svc.FaultByID(id)
	if err != nil {
		return err
	}
	// The same fault on this robot tells what helped before.
	before, err := h.svc.Faults(domain.FaultFilter{Filter: domain.Filter{To: time.Now().Add(time.Hour), RobotID: r.RobotID}, CodeID: r.CodeID})
	if err != nil {
		return err
	}
	var same []domain.FaultRow
	for _, x := range before {
		if x.ID != id && len(same) < 10 {
			same = append(same, x)
		}
	}
	history, err := h.svc.History("fault", id)
	if err != nil {
		return err
	}
	return c.Render("fault", r.Robot.Code+": "+r.Code.Label(), struct {
		R       domain.FaultRow
		Same    []domain.FaultRow
		Total   int
		History any
	}{r, same, len(before), history})
}

func (h *handler) faultDo(c *web.Ctx, message string, do func(id int64) error) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := do(id); err != nil {
		return err
	}
	return c.Redirect("/faults/"+web.IDString(id), "ok", message)
}

func (h *handler) faultTake(c *web.Ctx) error {
	return h.faultDo(c, "You look after this fault.", func(id int64) error { return h.svc.Take(c.Actor(), id) })
}

func (h *handler) faultClear(c *web.Ctx) error {
	return h.faultDo(c, "Fault cleared.", func(id int64) error { return h.svc.ClearByHand(c.Actor(), id) })
}

func (h *handler) faultNote(c *web.Ctx) error {
	f := c.Form()
	note := f.Text("note", "Note", 2000, true)
	if !f.OK() {
		return formFault(f)
	}
	return h.faultDo(c, "Note saved.", func(id int64) error { return h.svc.Explain(c.Actor(), id, note) })
}

func (h *handler) faultVoid(c *web.Ctx) error {
	f := c.Form()
	reason := f.Text("reason", "Reason", 300, false)
	void := f.Bool("void")
	if !f.OK() {
		return formFault(f)
	}
	message := "The fault counts again."
	if void {
		message = "The fault does not count in any figure."
	}
	return h.faultDo(c, message, func(id int64) error { return h.svc.SetVoid(c.Actor(), id, void, reason) })
}

// --- fixes ---

var fixStates = []web.Option{
	{Value: domain.FixOpen, Label: "Open"},
	{Value: domain.FixDone, Label: "Done, effect is watched"},
	{Value: domain.FixWorked, Label: "Worked"},
}

func (h *handler) fixList(c *web.Ctx) error {
	f := queryForm(c, "state", "robot")
	robots, err := h.robotOptions(false)
	if err != nil {
		return err
	}
	list, err := h.svc.Fixes(f.Choice("state", "State", fixStates, false), f.ID("robot", "Robot", false))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, list, 50)
	return c.Render("fixes", "Fixes", struct {
		F      *web.Form
		States []web.Option
		Robots []web.Option
		Rows   []domain.FixRow
		Pager  web.Pager
	}{f, fixStates, robots, rows, pager})
}

type fixForm struct {
	F      *web.Form
	ID     int64
	Codes  []web.Option
	Robots []web.Option
}

func (h *handler) newFixForm(f *web.Form, id int64) (fixForm, error) {
	d := fixForm{F: f, ID: id}
	var err error
	if d.Codes, err = h.codeOptions(); err != nil {
		return d, err
	}
	d.Robots, err = h.robotOptions(false)
	return d, err
}

func (h *handler) fixNew(c *web.Ctx) error {
	d, err := h.newFixForm(web.NewForm(map[string]string{"code_id": c.Query("code"), "robot_id": c.Query("robot")}), 0)
	if err != nil {
		return err
	}
	return c.Render("fix_form", "Plan a fix", d)
}

func (h *handler) fixEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.FixByID(id)
	if err != nil {
		return err
	}
	d, err := h.newFixForm(web.NewForm(map[string]string{"version": web.IDString(x.Version), "title": x.Title, "code_id": web.IDString(x.CodeID),
		"robot_id": web.IDString(x.RobotID), "owner": x.Owner, "due": x.Due, "note": x.Note}), id)
	if err != nil {
		return err
	}
	return c.Render("fix_form", "Edit fix", d)
}

func (h *handler) fixSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	x := domain.Fix{
		Title:   f.Text("title", "Fix", 120, true),
		CodeID:  f.ID("code_id", "Fault code", true),
		RobotID: f.ID("robot_id", "Robot", false),
		Owner:   f.Text("owner", "Responsible", 80, false),
		Due:     web.FormatDate(f.Date("due", "Finish by", false)),
		Note:    f.Text("note", "Note", 2000, false),
	}
	x.ID, x.Version = id, f.Int("version", "Version", 0, 1<<60, false)
	if f.OK() {
		id, err := h.svc.SaveFix(c.Actor(), x)
		if err == nil {
			return c.Redirect("/fixes/"+web.IDString(id), "ok", "Fix saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	d, err := h.newFixForm(f, id)
	if err != nil {
		return err
	}
	return c.RenderInvalid("fix_form", "Fix", d)
}

func (h *handler) fixShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	x, err := h.svc.FixByID(id)
	if err != nil {
		return err
	}
	history, err := h.svc.History("fix", id)
	if err != nil {
		return err
	}
	return c.Render("fix", x.Title, struct {
		X       domain.FixRow
		F       *web.Form
		History any
	}{x, web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now())}), history})
}

func (h *handler) fixDone(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	at := f.DateTime("at", "Time", true)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.FinishFix(c.Actor(), id, at); err != nil {
		return err
	}
	return c.Redirect("/fixes/"+web.IDString(id), "ok", "Recorded. From now on the fault rate is compared with the time before.")
}

func (h *handler) fixResult(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	worked := f.Bool("worked")
	note := f.Text("note", "Explanation", 500, true)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.JudgeFix(c.Actor(), id, worked, note); err != nil {
		return err
	}
	message := "The fix is open again."
	if worked {
		message = "Closed: the fix worked."
	}
	return c.Redirect("/fixes/"+web.IDString(id), "ok", message)
}

// --- import ---

var importKinds = []web.Option{{Value: "faults", Label: "Faults"}, {Value: "cycles", Label: "Cycles"}}

type importData struct {
	F     *web.Form
	Kinds []web.Option
}

func (h *handler) importForm(c *web.Ctx) error {
	return c.Render("import", "Import", importData{web.NewForm(map[string]string{"kind": "cycles"}), importKinds})
}

func (h *handler) importSave(c *web.Ctx) error {
	f := c.Form()
	kind := f.Choice("kind", "Content", importKinds, true)
	text := f.Get("lines")
	if raw, err := c.Upload("file"); err == nil && len(raw) > 0 {
		text = string(raw)
	}
	if f.OK() {
		load, target := h.svc.ImportCycles, "/compare"
		if kind == "faults" {
			load, target = h.svc.ImportFaults, "/faults"
		}
		res, err := load(c.Actor(), text)
		if err == nil {
			return c.Redirect(target, "ok", fmt.Sprintf("%d lines read, %d new %s, %d left out because they were stored already or are older than the last cycle.", res.Rows, res.Added, kind, res.Skipped))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("import", "Import", importData{f, importKinds})
}
