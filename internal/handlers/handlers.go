// Package handlers connects HTTP routes to the robot service.
package handlers

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/robot-cell-performance-dashboard/internal/domain"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/auth"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/fault"
	"zenvosoft.com/robot-cell-performance-dashboard/internal/platform/web"
)

type handler struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, h.dashboard)
	app.Page("GET /compare", auth.Viewer, h.compare)
	app.Page("GET /compare.csv", auth.Viewer, h.compareCSV)
	app.Page("GET /analysis", auth.Viewer, h.analysis)
	app.Page("GET /analysis.csv", auth.Viewer, h.analysisCSV)

	app.Page("GET /faults", auth.Viewer, h.faultList)
	app.Page("GET /faults.csv", auth.Viewer, h.faultCSV)
	app.Page("GET /faults/{id}", auth.Viewer, h.faultShow)
	app.Page("POST /faults/{id}/take", auth.Operator, h.faultTake)
	app.Page("POST /faults/{id}/clear", auth.Operator, h.faultClear)
	app.Page("POST /faults/{id}/note", auth.Operator, h.faultNote)
	app.Page("POST /faults/{id}/void", auth.Supervisor, h.faultVoid)

	app.Page("GET /fixes", auth.Viewer, h.fixList)
	app.Page("GET /fixes/new", auth.Supervisor, h.fixNew)
	app.Page("POST /fixes/new", auth.Supervisor, h.fixSave)
	app.Page("GET /fixes/{id}", auth.Viewer, h.fixShow)
	app.Page("GET /fixes/{id}/edit", auth.Supervisor, h.fixEdit)
	app.Page("POST /fixes/{id}/edit", auth.Supervisor, h.fixSave)
	app.Page("POST /fixes/{id}/done", auth.Supervisor, h.fixDone)
	app.Page("POST /fixes/{id}/result", auth.Supervisor, h.fixResult)

	app.Page("GET /robots", auth.Viewer, h.robotList)
	app.Page("GET /robots/new", auth.Supervisor, h.robotNew)
	app.Page("POST /robots/new", auth.Supervisor, h.robotSave)
	app.Page("GET /robots/{id}", auth.Viewer, h.robotShow)
	app.Page("GET /robots/{id}/edit", auth.Supervisor, h.robotEdit)
	app.Page("POST /robots/{id}/edit", auth.Supervisor, h.robotSave)
	app.Page("POST /robots/{id}/reference", auth.Supervisor, h.robotReference)
	app.Page("GET /programs", auth.Viewer, h.programList)
	app.Page("GET /programs/new", auth.Supervisor, h.programNew)
	app.Page("POST /programs/new", auth.Supervisor, h.programSave)
	app.Page("GET /programs/{id}/edit", auth.Supervisor, h.programEdit)
	app.Page("POST /programs/{id}/edit", auth.Supervisor, h.programSave)
	app.Page("GET /codes", auth.Viewer, h.codeList)
	app.Page("GET /codes/new", auth.Supervisor, h.codeNew)
	app.Page("POST /codes/new", auth.Supervisor, h.codeSave)
	app.Page("GET /codes/{id}/edit", auth.Supervisor, h.codeEdit)
	app.Page("POST /codes/{id}/edit", auth.Supervisor, h.codeSave)
	app.Page("GET /cells", auth.Viewer, h.cellList)
	app.Page("GET /cells/new", auth.Supervisor, h.cellNew)
	app.Page("POST /cells/new", auth.Supervisor, h.cellSave)
	app.Page("GET /cells/{id}/edit", auth.Supervisor, h.cellEdit)
	app.Page("POST /cells/{id}/edit", auth.Supervisor, h.cellSave)
	app.Page("POST /cells/{id}/delete", auth.Supervisor, h.cellDelete)
	app.Page("GET /import", auth.Supervisor, h.importForm)
	app.Page("POST /import", auth.Supervisor, h.importSave)
	app.Page("GET /settings", auth.Supervisor, h.settingsForm)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	h.registerAPI(app)
}

// formFault turns the errors of a small form into one message.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func queryForm(c *web.Ctx, names ...string) *web.Form {
	values := make(map[string]string, len(names))
	for _, n := range names {
		values[n] = c.Query(n)
	}
	return web.NewForm(values)
}

func today() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
}

// period reads the from and to days of a filter and returns the start of the
// first day and the end of the last one.
func period(f *web.Form, days int) (from, to time.Time) {
	from, to = f.Date("from", "From", false), f.Date("to", "To", false)
	if to.IsZero() {
		to = today()
	}
	if from.IsZero() {
		from = to.AddDate(0, 0, 1-days)
	}
	if to.Before(from) {
		f.Fail("to", "The end date is before the start date.")
		to = from
	}
	if from.Before(to.AddDate(-2, 0, 0)) {
		f.Fail("from", "Choose at most two years.")
		from = to.AddDate(-2, 0, 0)
	}
	f.Values.Set("from", web.FormatDate(from))
	f.Values.Set("to", web.FormatDate(to))
	return from, to.AddDate(0, 0, 1)
}

// choices turns records into select options.
func choices[T interface{ Label() string }](list []T, err error, id func(T) int64) ([]web.Option, error) {
	out := make([]web.Option, 0, len(list))
	for _, x := range list {
		out = append(out, web.Option{Value: web.IDString(id(x)), Label: x.Label()})
	}
	return out, err
}

func (h *handler) robotOptions(activeOnly bool) ([]web.Option, error) {
	list, err := h.svc.Robots(activeOnly)
	return choices(list, err, func(r domain.Robot) int64 { return r.ID })
}

func (h *handler) programOptions(activeOnly bool) ([]web.Option, error) {
	list, err := h.svc.Programs(activeOnly)
	return choices(list, err, func(p domain.Program) int64 { return p.ID })
}

func (h *handler) cellOptions() ([]web.Option, error) {
	list, err := h.svc.Cells()
	return choices(list, err, func(c domain.Cell) int64 { return c.ID })
}

func (h *handler) codeOptions() ([]web.Option, error) {
	list, err := h.svc.Codes()
	return choices(list, err, func(c domain.Code) int64 { return c.ID })
}

var categoryOptions = func() []web.Option {
	var out []web.Option
	for _, c := range domain.Categories {
		out = append(out, web.Option{Value: c.Key, Label: c.Label})
	}
	return out
}()

func rounded(v float64, digits int) string {
	p := math.Pow(10, float64(digits))
	return web.FormatFloat(math.Round(v*p)/p + 0)
}

// --- live page ---

// spark is one of the last cycles in the small chart of a tile.
type spark struct {
	X, Y, W, H float64
	Class      string
	Title      string
}

type tile struct {
	domain.Tile
	Sparks []spark
}

const (
	sparkW = 200.0
	sparkH = 40.0
)

// sparks draws the last cycles. The highest bar is the longest undisturbed
// cycle; interrupted cycles are cut off there.
func sparks(cycles []domain.Cycle) []spark {
	top := 0.0
	for _, c := range cycles {
		if !c.Broken {
			top = max(top, c.Own())
		}
	}
	if top == 0 {
		return nil
	}
	const most = 50
	w := sparkW / most
	out := make([]spark, 0, len(cycles))
	for i, c := range cycles {
		height := max(1, min(1, c.Own()/top)*sparkH)
		class := "ok"
		switch {
		case c.Broken:
			class = "broken"
		case c.NOK:
			class = "nok"
		}
		out = append(out, spark{X: sparkW - w*float64(len(cycles)-i), Y: sparkH - height, W: w * .75, H: height, Class: class,
			Title: c.End.Local().Format("15:04:05") + ", " + rounded(c.Own(), 2) + " s"})
	}
	return out
}

func (h *handler) dashboard(c *web.Ctx) error {
	f := queryForm(c, "cell")
	cells, err := h.cellOptions()
	if err != nil {
		return err
	}
	b, err := h.svc.Board(f.ID("cell", "Cell", false))
	if err != nil {
		return err
	}
	tiles := make([]tile, 0, len(b.Tiles))
	for _, t := range b.Tiles {
		tiles = append(tiles, tile{t, sparks(t.Bars)})
	}
	return c.Render("dashboard", "Live", struct {
		F     *web.Form
		Cells []web.Option
		B     domain.Board
		Tiles []tile
	}{f, cells, b, tiles})
}

// --- comparison ---

// boxRow is one robot in the chart of cycle times, in drawing units.
type boxRow struct {
	Y                       float64
	Label                   string
	P10, P25, P50, P75, P90 float64
	Best                    bool
	Title                   string
}

// Width is the length of the box.
func (r boxRow) Width() float64 { return max(1.5, r.P75-r.P25) }

type tick struct {
	Pos   float64
	Label string
}

type boxChart struct {
	W, H   float64
	Rows   []boxRow
	Ticks  []tick
	Target float64 // zero for none
}

// Full is the height with the scale below the rows.
func (c *boxChart) Full() float64 { return c.H + 24 }

// step rounds a distance up to 1, 2 or 5 times a power of ten.
func step(v float64) float64 {
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 5} {
		if v <= m*p*1.0001 {
			return m * p
		}
	}
	return 10 * p
}

func newBoxChart(rows []domain.Row, target float64) *boxChart {
	low, high := math.Inf(1), 0.0
	for _, r := range rows {
		if r.Timed() > 0 {
			low, high = min(low, r.Q[0]), max(high, r.Q[4])
		}
	}
	if high == 0 {
		return nil
	}
	if target > 0 {
		low, high = min(low, target), max(high, target)
	}
	gap := step(max(high-low, high*.02) / 5)
	low, high = math.Floor(low/gap)*gap, math.Ceil(high/gap+.01)*gap
	c := &boxChart{W: 700}
	x := func(v float64) float64 { return (v - low) / (high - low) * c.W }
	for v := low; v <= high+gap/2; v += gap {
		c.Ticks = append(c.Ticks, tick{x(v), rounded(v, 3)})
	}
	for _, r := range rows {
		if r.Timed() == 0 {
			continue
		}
		c.Rows = append(c.Rows, boxRow{Y: c.H + 18, Label: r.Robot.Code, P10: x(r.Q[0]), P25: x(r.Q[1]), P50: x(r.Q[2]), P75: x(r.Q[3]), P90: x(r.Q[4]), Best: r.Best,
			Title: fmt.Sprintf("%s: half of the cycles between %s and %s s, median %s s", r.Robot.Label(), rounded(r.Q[1], 2), rounded(r.Q[3], 2), rounded(r.Q[2], 2))})
		c.H += 36
	}
	if target > 0 {
		c.Target = x(target)
	}
	return c
}

type compareData struct {
	F        *web.Form
	Programs []web.Option
	Cells    []web.Option
	C        domain.Comparison
	Chart    *boxChart
	Rates    []web.Point
	Export   string
}

func (h *handler) comparePage(c *web.Ctx) (compareData, error) {
	d := compareData{F: queryForm(c, "from", "to", "program", "cell"), Export: "/compare.csv?" + c.R.URL.RawQuery}
	var err error
	if d.Programs, err = h.programOptions(false); err != nil {
		return d, err
	}
	if d.Cells, err = h.cellOptions(); err != nil {
		return d, err
	}
	from, to := period(d.F, 7)
	d.C, err = h.svc.Compare(domain.Filter{From: from, To: to, ProgramID: d.F.ID("program", "Program", false), CellID: d.F.ID("cell", "Cell", false)})
	if err != nil {
		return d, err
	}
	if d.C.Program.ID != 0 {
		d.Chart = newBoxChart(d.C.Rows, d.C.Program.Target)
	}
	for _, r := range d.C.Rows {
		if r.N > 0 {
			d.Rates = append(d.Rates, web.Point{Label: r.Robot.Label(), Value: r.PerThousand(), Text: fmt.Sprintf("%s (%d)", rounded(r.PerThousand(), 2), r.Faults)})
		}
	}
	sort.SliceStable(d.Rates, func(i, j int) bool { return d.Rates[i].Value > d.Rates[j].Value })
	return d, nil
}

func (h *handler) compare(c *web.Ctx) error {
	d, err := h.comparePage(c)
	if err != nil {
		return err
	}
	return c.Render("compare", "Compare robots", d)
}

func (h *handler) compareCSV(c *web.Ctx) error {
	d, err := h.comparePage(c)
	if err != nil {
		return err
	}
	one := d.C.Program.ID != 0
	rows := make([][]string, 0, len(d.C.Rows))
	for _, r := range d.C.Rows {
		median, p90, behind := "", "", ""
		// A median across different programs would mean nothing.
		if one && r.Timed() > 0 {
			median, p90 = rounded(r.Median(), 3), rounded(r.P90(), 3)
			if r.Compared {
				behind = rounded(r.Behind, 2)
			}
		}
		between, mean := "", ""
		if r.Faults > 0 {
			between, mean = rounded(r.Between().Minutes(), 2), rounded(r.MeanFault().Minutes(), 2)
		}
		rows = append(rows, []string{r.Robot.Code, r.Cell.Code, web.FormatFloat(float64(r.N)), median, p90, rounded(r.MeanWait(), 3), behind,
			rounded(r.Lost.Hours(), 3), web.FormatFloat(float64(r.Faults)), rounded(r.PerThousand(), 3), between, mean,
			rounded(r.Down.Hours(), 3), rounded(r.Availability(), 2), rounded(r.NOKShare(), 2)})
	}
	return c.CSV("robots.csv", []string{"robot", "cell", "cycles", "median s", "P90 s", "mean waiting s", "slower than best %", "lost hours", "faults",
		"faults per 1000 cycles", "minutes between faults", "mean fault minutes", "hours in faults", "technical availability %", "bad cycles %"}, rows)
}

// --- fault analysis ---

type heatCell struct {
	N     int
	Rate  string
	Shade string // share of the darkest colour, 0 to 1
}

type heatRow struct {
	domain.CodeRow
	Cells []heatCell
	Share float64 // of the time in faults, percent
}

type analysisData struct {
	F          *web.Form
	Robots     []web.Option
	Programs   []web.Option
	Cells      []web.Option
	A          domain.Analysis
	Rows       []heatRow
	Pager      web.Pager
	Categories []web.Point
	Hours      []web.Point
	Export     string
}

func (h *handler) analysisPage(c *web.Ctx) (analysisData, error) {
	d := analysisData{F: queryForm(c, "from", "to", "robot", "program", "cell"), Export: "/analysis.csv?" + c.R.URL.RawQuery}
	var err error
	if d.Robots, err = h.robotOptions(false); err != nil {
		return d, err
	}
	if d.Programs, err = h.programOptions(false); err != nil {
		return d, err
	}
	if d.Cells, err = h.cellOptions(); err != nil {
		return d, err
	}
	from, to := period(d.F, 14)
	d.A, err = h.svc.Analyse(domain.Filter{From: from, To: to, RobotID: d.F.ID("robot", "Robot", false),
		ProgramID: d.F.ID("program", "Program", false), CellID: d.F.ID("cell", "Cell", false)})
	if err != nil {
		return d, err
	}
	for _, r := range d.A.Codes {
		row := heatRow{CodeRow: r}
		top := 0.0
		for _, v := range r.Per {
			top = max(top, v)
		}
		for i, v := range r.Per {
			x := heatCell{N: r.Counts[i], Shade: "0"}
			if d.A.Cycles[i] > 0 {
				x.Rate = rounded(v, 2)
			}
			if top > 0 {
				x.Shade = rounded(v/top*.75, 2)
			}
			row.Cells = append(row.Cells, x)
		}
		if d.A.Total.Down > 0 {
			row.Share = float64(r.Down) / float64(d.A.Total.Down) * 100
		}
		d.Rows = append(d.Rows, row)
	}
	points := func(list []domain.Named) (out []web.Point) {
		for _, x := range list {
			out = append(out, web.Point{Label: x.Label, Value: x.Down.Hours(), Text: fmt.Sprintf("%s, %d", web.Duration(x.Down), x.N)})
		}
		return out
	}
	d.Categories, d.Hours = points(d.A.Categories), points(d.A.Hours)
	return d, nil
}

func (h *handler) analysis(c *web.Ctx) error {
	d, err := h.analysisPage(c)
	if err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, d.Rows, 40)
	return c.Render("analysis", "Fault analysis", d)
}

func (h *handler) analysisCSV(c *web.Ctx) error {
	d, err := h.analysisPage(c)
	if err != nil {
		return err
	}
	header := []string{"code", "text", "category", "faults", "minutes", "robots"}
	for _, r := range d.A.Robots {
		header = append(header, r.Code)
	}
	rows := make([][]string, 0, len(d.Rows))
	for _, r := range d.Rows {
		line := []string{r.Code.Code, r.Code.Text, r.Code.CategoryText(), web.FormatFloat(float64(r.N)), rounded(r.Down.Minutes(), 2), web.FormatFloat(float64(r.Robots))}
		for _, n := range r.Counts {
			line = append(line, web.FormatFloat(float64(n)))
		}
		rows = append(rows, line)
	}
	return c.CSV("fault-codes.csv", header, rows)
}
