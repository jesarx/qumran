package main

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Estadísticas del dashboard basadas en la fecha de alta de los libros.
//
// Cargas masivas: los libros que comparten exactamente el mismo created_at
// con muchos otros (p. ej. la importación inicial de 708 libros) no son
// "altas" reales; se detectan y se muestran aparte, si no aplastarían
// cualquier gráfica mensual.
//
// Zona horaria: created_at es `timestamp without time zone` escrito con el
// TimeZone del servidor de BD. Se interpreta en esa zona y se convierte a
// APP_TIMEZONE, para que día de la semana / hora reflejen la hora local real.

const bulkThreshold = 20 // libros con el mismo timestamp exacto ⇒ carga masiva

var monthsShort = []string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"}
var monthsLong = []string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"}
var weekdaysShort = []string{"lun", "mar", "mié", "jue", "vie", "sáb", "dom"}

type statsBook struct {
	ID       int       `db:"id"`
	Title    string    `db:"title"`
	TS       time.Time `db:"ts"` // hora local (APP_TIMEZONE) etiquetada como UTC
	Category string    `db:"category"`
	CatSlug  string    `db:"cat_slug"`
	Bulk     bool      `db:"bulk"`
}

func (db *DB) loadStatsBooks(ctx context.Context, tz string) ([]statsBook, error) {
	rows, err := db.pool.Query(ctx, `
		WITH bulk AS (
			SELECT created_at FROM books
			WHERE created_at IS NOT NULL
			GROUP BY created_at HAVING COUNT(*) >= $2
		)
		SELECT b.id, b.title,
			((b.created_at AT TIME ZONE current_setting('TimeZone')) AT TIME ZONE $1) AS ts,
			COALESCE(c.name, '') AS category,
			COALESCE(c.slug, '') AS cat_slug,
			EXISTS (SELECT 1 FROM bulk WHERE bulk.created_at = b.created_at) AS bulk
		FROM books b
		LEFT JOIN categories c ON c.id = b.category_id
		WHERE b.created_at IS NOT NULL
		ORDER BY b.created_at, b.id`, tz, bulkThreshold)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[statsBook])
}

// ---- Modelos de vista -------------------------------------------------------

type KPI struct {
	Label string
	Value string
	Sub   string
	Href  string
	Trend int // 1 sube, -1 baja, 0 neutro (colorea el Sub)
}

type GridLine struct {
	Y     float64
	Label string
}

type ChartBar struct {
	X, Y, W, H float64
	CX         float64 // centro, para etiquetas
	Label      string  // eje X ("" = sin etiqueta)
	ValueLabel string  // encima de la barra ("" = sin etiqueta)
	Title      string  // tooltip
	Partial    bool    // periodo en curso
}

type BarChart struct {
	W, H                     float64
	Left, Right, Top, Bottom float64
	Bars                     []ChartBar
	Grid                     []GridLine
	HasAvg                   bool
	AvgY                     float64
	AvgLabel                 string
}

type LinePoint struct {
	X, Y  float64
	Title string
}

type XLabel struct {
	X     float64
	Label string
}

type LineChart struct {
	W, H                     float64
	Left, Right, Top, Bottom float64
	Path, Area               string
	Points                   []LinePoint
	Grid                     []GridLine
	XLabels                  []XLabel
	Last                     LinePoint
	LastLabel                string
}

type HeatCell struct {
	X, Y  float64
	Level int
	Title string
}

type Heatmap struct {
	W, H       float64
	Cells      []HeatCell
	Months     []XLabel
	Days       []GridLine // etiquetas de día (Y)
	Total      int
	ActiveDays int
	BestDay    string
}

type CategoryShare struct {
	Name    string
	Slug    string
	Count   int
	Percent float64
}

type DateStats struct {
	HasData     bool
	KPIs        []KPI
	ImportCount int
	ImportDate  string
	Monthly     BarChart
	Growth      LineChart
	Heatmap     Heatmap
	Weekday     BarChart
	Hours       BarChart
	Categories  []CategoryShare
	TopWeekday  string
	TopHour     string
	TZ          string
}

// ---- Escalas ----------------------------------------------------------------

// niceStep picks 1, 2 o 5 × 10^k ≥ raw.
func niceStep(raw float64) float64 {
	if raw <= 0 {
		return 1
	}
	exp := math.Floor(math.Log10(raw))
	base := math.Pow(10, exp)
	for _, m := range []float64{1, 2, 5, 10} {
		if m*base >= raw {
			return m * base
		}
	}
	return 10 * base
}

func fmtNum(v float64) string {
	if v == math.Trunc(v) {
		return fmt.Sprintf("%d", int(v))
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", v), "0"), ".")
}

type barOpts struct {
	ShowValues  bool
	LabelEvery  int // 1 = todas
	Avg         float64
	HasAvg      bool
	PartialLast bool
}

func buildBarChart(labels, titles []string, values []int, w, h float64, o barOpts) BarChart {
	c := BarChart{W: w, H: h, Left: 28, Right: w - 4, Top: 14, Bottom: h - 22}
	maxV := 0.0
	for _, v := range values {
		maxV = math.Max(maxV, float64(v))
	}
	if o.HasAvg {
		maxV = math.Max(maxV, o.Avg)
	}
	step := niceStep(maxV / 4)
	top := step * math.Ceil(maxV/step)
	if top == 0 {
		top, step = 4, 1
	}
	yOf := func(v float64) float64 { return c.Bottom - v/top*(c.Bottom-c.Top) }
	for v := 0.0; v <= top+1e-9; v += step {
		c.Grid = append(c.Grid, GridLine{Y: yOf(v), Label: fmtNum(v)})
	}
	n := float64(len(values))
	band := (c.Right - c.Left) / n
	bw := band * 0.64
	every := o.LabelEvery
	if every < 1 {
		every = 1
	}
	for i, v := range values {
		x := c.Left + float64(i)*band + (band-bw)/2
		y := yOf(float64(v))
		b := ChartBar{X: x, Y: y, W: bw, H: c.Bottom - y, CX: x + bw/2, Title: titles[i]}
		if i%every == 0 {
			b.Label = labels[i]
		}
		if o.ShowValues && v > 0 {
			b.ValueLabel = fmt.Sprintf("%d", v)
		}
		if o.PartialLast && i == len(values)-1 {
			b.Partial = true
		}
		c.Bars = append(c.Bars, b)
	}
	if o.HasAvg && o.Avg > 0 {
		c.HasAvg = true
		c.AvgY = yOf(o.Avg)
		c.AvgLabel = "prom. " + fmtNum(math.Round(o.Avg*10)/10)
	}
	return c
}

// ---- Cálculo ----------------------------------------------------------------

func monthKey(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC) }
func dayKey(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
func monthLabel(t time.Time) string { return fmt.Sprintf("%s %d", monthsShort[t.Month()-1], t.Year()) }
func plural(n int, s, p string) string {
	if n == 1 {
		return s
	}
	return p
}
func libros(n int) string { return fmt.Sprintf("%d %s", n, plural(n, "libro", "libros")) }

func agoLabel(days int) string {
	switch {
	case days <= 0:
		return "hoy"
	case days == 1:
		return "ayer"
	case days < 60:
		return fmt.Sprintf("hace %d días", days)
	default:
		return fmt.Sprintf("hace %d meses", days/30)
	}
}

func (app *application) buildDateStats(ctx context.Context) (*DateStats, error) {
	books, err := app.db.loadStatsBooks(ctx, app.location.String())
	if err != nil {
		return nil, err
	}
	n := time.Now().In(app.location)
	now := time.Date(n.Year(), n.Month(), n.Day(), n.Hour(), n.Minute(), n.Second(), 0, time.UTC)
	today := dayKey(now)
	thisMonth := monthKey(now)

	st := &DateStats{TZ: app.location.String()}

	// Separar carga masiva de altas reales
	var added []statsBook
	var importDate time.Time
	totalByMonth := map[time.Time]int{} // todos los libros (para crecimiento)
	for _, b := range books {
		totalByMonth[monthKey(b.TS)]++
		if b.Bulk {
			st.ImportCount++
			if importDate.IsZero() {
				importDate = b.TS
			}
			continue
		}
		added = append(added, b)
	}
	if st.ImportCount > 0 {
		st.ImportDate = fmt.Sprintf("%d %s %d", importDate.Day(), monthsShort[importDate.Month()-1], importDate.Year())
	}
	if len(added) == 0 {
		return st, nil
	}
	st.HasData = true

	byMonth := map[time.Time]int{}
	byDay := map[time.Time]int{}
	for _, b := range added {
		byMonth[monthKey(b.TS)]++
		byDay[dayKey(b.TS)]++
	}

	// --- KPIs ---
	prevMonth := thisMonth.AddDate(0, -1, 0)
	cur, prev := byMonth[thisMonth], byMonth[prevMonth]
	k1 := KPI{Label: "Este mes", Value: fmt.Sprintf("%d", cur), Href: "/books"}
	switch {
	case cur > prev:
		k1.Sub, k1.Trend = fmt.Sprintf("+%d vs %s", cur-prev, monthsLong[prevMonth.Month()-1]), 1
	case cur < prev:
		k1.Sub, k1.Trend = fmt.Sprintf("%d en %s", prev, monthsLong[prevMonth.Month()-1]), -1
	default:
		k1.Sub = fmt.Sprintf("igual que %s", monthsLong[prevMonth.Month()-1])
	}

	yearCount, lastYearCount := 0, 0
	for m, c := range byMonth {
		switch m.Year() {
		case now.Year():
			yearCount += c
		case now.Year() - 1:
			lastYearCount += c
		}
	}
	k2 := KPI{Label: "Este año", Value: fmt.Sprintf("%d", yearCount),
		Sub: fmt.Sprintf("%d en %d", lastYearCount, now.Year()-1)}

	// promedio de los 12 meses completos anteriores
	sum12 := 0
	for i := 1; i <= 12; i++ {
		sum12 += byMonth[thisMonth.AddDate(0, -i, 0)]
	}
	avg12 := float64(sum12) / 12
	k3 := KPI{Label: "Promedio mensual", Value: fmtNum(math.Round(avg12*10) / 10), Sub: "últimos 12 meses"}

	var bestM time.Time
	bestC := -1
	for m, c := range byMonth {
		if c > bestC || c == bestC && m.After(bestM) {
			bestM, bestC = m, c
		}
	}
	k4 := KPI{Label: "Mejor mes", Value: fmt.Sprintf("%d", bestC), Sub: monthLabel(bestM)}

	last := added[len(added)-1]
	days := int(today.Sub(dayKey(last.TS)).Hours() / 24)
	k5 := KPI{Label: "Último agregado", Value: agoLabel(days), Sub: truncate(last.Title, 34),
		Href: fmt.Sprintf("/books/%d", last.ID)}
	st.KPIs = []KPI{k1, k2, k3, k4, k5}

	// --- Libros por mes: 12 meses completos + el actual ---
	{
		var labels, titles []string
		var values []int
		for i := 12; i >= 0; i-- {
			m := thisMonth.AddDate(0, -i, 0)
			c := byMonth[m]
			lbl := monthsShort[m.Month()-1]
			if m.Month() == time.January || i == 12 {
				lbl += fmt.Sprintf(" %02d", m.Year()%100)
			}
			labels = append(labels, lbl)
			t := fmt.Sprintf("%s %d: %s", monthsLong[m.Month()-1], m.Year(), libros(c))
			if i == 0 {
				t += " (mes en curso)"
			}
			titles = append(titles, t)
			values = append(values, c)
		}
		st.Monthly = buildBarChart(labels, titles, values, 720, 230,
			barOpts{ShowValues: true, LabelEvery: 1, Avg: avg12, HasAvg: true, PartialLast: true})
	}

	// --- Crecimiento: total acumulado al cierre de cada mes ---
	{
		first := monthKey(books[0].TS)
		var months []time.Time
		for m := first; !m.After(thisMonth); m = m.AddDate(0, 1, 0) {
			months = append(months, m)
		}
		cum := make([]int, len(months))
		running := 0
		for i, m := range months {
			running += totalByMonth[m]
			cum[i] = running
		}
		st.Growth = buildLineChart(months, cum, 460, 300)
	}

	// --- Ventana del último año (heatmap, día y hora, categorías) ---
	weekStart := func(t time.Time) time.Time { // lunes
		wd := (int(t.Weekday()) + 6) % 7
		return t.AddDate(0, 0, -wd)
	}
	start := weekStart(today).AddDate(0, 0, -52*7)
	var weekday [7]int
	var hours [24]int
	catCount := map[string]*CategoryShare{}
	inWindow := 0
	for _, b := range added {
		if b.TS.Before(start) {
			continue
		}
		inWindow++
		weekday[(int(b.TS.Weekday())+6)%7]++
		hours[b.TS.Hour()]++
		if b.Category != "" {
			cs, ok := catCount[b.Category]
			if !ok {
				cs = &CategoryShare{Name: b.Category, Slug: b.CatSlug}
				catCount[b.Category] = cs
			}
			cs.Count++
		}
	}
	st.Heatmap = buildHeatmap(start, today, byDay)

	{
		var titles []string
		maxI := 0
		for i, v := range weekday {
			titles = append(titles, fmt.Sprintf("%s: %s", weekdaysShort[i], libros(v)))
			if v > weekday[maxI] {
				maxI = i
			}
		}
		st.Weekday = buildBarChart(weekdaysShort, titles, weekday[:], 340, 200, barOpts{ShowValues: true, LabelEvery: 1})
		if inWindow > 0 {
			names := []string{"lunes", "martes", "miércoles", "jueves", "viernes", "sábados", "domingos"}
			st.TopWeekday = names[maxI]
		}
	}
	{
		var labels, titles []string
		maxH := 0
		for h, v := range hours {
			labels = append(labels, fmt.Sprintf("%dh", h))
			titles = append(titles, fmt.Sprintf("%02d:00–%02d:59: %s", h, h, libros(v)))
			if v > hours[maxH] {
				maxH = h
			}
		}
		st.Hours = buildBarChart(labels, titles, hours[:], 340, 200, barOpts{LabelEvery: 6})
		if inWindow > 0 {
			st.TopHour = fmt.Sprintf("%d:00 y %d:00", maxH, maxH+1)
		}
	}

	for _, cs := range catCount {
		cs.Percent = float64(cs.Count) / float64(inWindow) * 100
		st.Categories = append(st.Categories, *cs)
	}
	sort.Slice(st.Categories, func(i, j int) bool {
		if st.Categories[i].Count != st.Categories[j].Count {
			return st.Categories[i].Count > st.Categories[j].Count
		}
		return st.Categories[i].Name < st.Categories[j].Name
	})
	if len(st.Categories) > 8 {
		st.Categories = st.Categories[:8]
	}
	return st, nil
}

func buildLineChart(months []time.Time, values []int, w, h float64) LineChart {
	c := LineChart{W: w, H: h, Left: 36, Right: w - 40, Top: 14, Bottom: h - 22}
	minV, maxV := math.Inf(1), math.Inf(-1)
	for _, v := range values {
		minV = math.Min(minV, float64(v))
		maxV = math.Max(maxV, float64(v))
	}
	if maxV == minV {
		minV, maxV = minV-5, maxV+5
	}
	step := niceStep((maxV - minV) / 4)
	lo := step * math.Floor(minV/step)
	hi := step * math.Ceil(maxV/step)
	yOf := func(v float64) float64 { return c.Bottom - (v-lo)/(hi-lo)*(c.Bottom-c.Top) }
	for v := lo; v <= hi+1e-9; v += step {
		c.Grid = append(c.Grid, GridLine{Y: yOf(v), Label: fmtNum(v)})
	}
	xOf := func(i int) float64 {
		if len(values) == 1 {
			return (c.Left + c.Right) / 2
		}
		return c.Left + float64(i)/float64(len(values)-1)*(c.Right-c.Left)
	}
	var path, area strings.Builder
	every := int(math.Ceil(float64(len(months)) / 5))
	for i, v := range values {
		p := LinePoint{X: xOf(i), Y: yOf(float64(v)),
			Title: fmt.Sprintf("%s %d: %s en total", monthsLong[months[i].Month()-1], months[i].Year(), libros(v))}
		c.Points = append(c.Points, p)
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		fmt.Fprintf(&path, "%s%.1f %.1f ", cmd, p.X, p.Y)
		if i%every == 0 {
			c.XLabels = append(c.XLabels, XLabel{X: p.X, Label: fmt.Sprintf("%s %02d", monthsShort[months[i].Month()-1], months[i].Year()%100)})
		}
	}
	c.Path = strings.TrimSpace(path.String())
	fmt.Fprintf(&area, "%s L%.1f %.1f L%.1f %.1f Z", c.Path, c.Points[len(c.Points)-1].X, c.Bottom, c.Points[0].X, c.Bottom)
	c.Area = area.String()
	c.Last = c.Points[len(c.Points)-1]
	c.LastLabel = fmt.Sprintf("%d", values[len(values)-1])
	return c
}

func buildHeatmap(start, today time.Time, byDay map[time.Time]int) Heatmap {
	const cell, gap, left, top = 11.0, 3.0, 28.0, 16.0
	stepPx := cell + gap
	hm := Heatmap{W: left + 53*stepPx, H: top + 7*stepPx}
	for i, d := range []string{"lun", "", "mié", "", "vie", "", ""} {
		if d != "" {
			hm.Days = append(hm.Days, GridLine{Y: top + float64(i)*stepPx + cell - 2, Label: d})
		}
	}
	lastLabelCol := -10
	bestDay, bestN := time.Time{}, 0
	for col := 0; col < 53; col++ {
		for row := 0; row < 7; row++ {
			d := start.AddDate(0, 0, col*7+row)
			if d.After(today) {
				continue
			}
			if d.Day() == 1 && col-lastLabelCol >= 3 {
				hm.Months = append(hm.Months, XLabel{X: left + float64(col)*stepPx, Label: monthsShort[d.Month()-1]})
				lastLabelCol = col
			}
			c := byDay[d]
			lvl := 0
			switch {
			case c >= 8:
				lvl = 4
			case c >= 4:
				lvl = 3
			case c >= 2:
				lvl = 2
			case c == 1:
				lvl = 1
			}
			if c > 0 {
				hm.Total += c
				hm.ActiveDays++
				if c > bestN {
					bestDay, bestN = d, c
				}
			}
			hm.Cells = append(hm.Cells, HeatCell{
				X: left + float64(col)*stepPx, Y: top + float64(row)*stepPx, Level: lvl,
				Title: fmt.Sprintf("%d de %s de %d: %s", d.Day(), monthsLong[d.Month()-1], d.Year(), libros(c)),
			})
		}
	}
	if bestN > 0 {
		hm.BestDay = fmt.Sprintf("%d de %s (%s)", bestDay.Day(), monthsLong[bestDay.Month()-1], libros(bestN))
	}
	return hm
}
