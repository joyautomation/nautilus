package project

import (
	"encoding/json"
	"fmt"
	"math"
)

// MimicUnpipedRule warns of a pump or valve that no pipe meets, on a screen
// that has pipes (#2192). check.disable takes it.
const MimicUnpipedRule = "mimics/unpiped"

// unpipedSlack is how far a pipe may pass from a box and still meet it, in
// canvas units.
const unpipedSlack = 8

type unpipedEquip struct {
	ID        string  `json:"id"`
	Component string  `json:"component"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Width     float64 `json:"width"`
	Height    float64 `json:"height"`
	Label     string  `json:"label"`
	// Dir is a Conveyor's props.dir.
	Props struct {
		Dir any `json:"dir"`
	} `json:"props"`

	// kind is the kit symbol it draws as: its component, or the one that
	// component was copied from. ports are the copy's own.
	kind  string
	ports []ScreenPort
}

// box is where the drawing sits: the kit's proportions where no height is
// given (hmi drawings.ts).
func (e unpipedEquip) box() (w, h float64) {
	natural, ok := map[string][2]float64{"Tank": {220, 260}, "Pump": {120, 110}, "PeristalticPump": {120, 110}, "Valve": {90, 80}, "Conveyor": {160, 90}}[e.kind]
	if !ok {
		natural = [2]float64{100, 100}
	}
	w, h = e.Width, e.Height
	if w <= 0 {
		w = natural[0]
	}
	if h <= 0 {
		h = w * natural[1] / natural[0]
	}
	return w, h
}

// isPump reports whether a kit symbol draws a pump, which has its discharge
// on top.
func isPump(kind string) bool { return kind == "Pump" || kind == "PeristalticPump" }

// anchor is about where a pipe anchored at port leaves the drawing. A Tank's
// ports are on its vessel, which is inset in its box.
func (e unpipedEquip) anchor(port string) [2]float64 {
	w, h := e.box()
	x, y := e.X, e.Y
	for _, p := range e.ports {
		px, okx := p.X.(float64)
		py, oky := p.Y.(float64)
		if p.Name == port && p.Part == "" && okx && oky {
			return [2]float64{x + px*w, y + py*h}
		}
	}
	if e.kind == "Tank" {
		k := math.Min(w/220, h/260)
		bottom := 10 * k
		if e.Label != "" {
			bottom = 32 * k
		}
		x, y, w, h = x+12*k, y+10*k, w-56*k, h-10*k-bottom
	}
	if e.kind == "Conveyor" && (port == "in" || port == "out") {
		// the chutes' mouths, in the drawing's 160 x 90 (hmi drawings.ts)
		k := math.Min(w/160, h/90)
		px, py := 30.0, 4.0
		if port == "out" {
			px, py = 142, 72
		}
		if e.Props.Dir == "left" {
			px = 160 - px
		}
		return [2]float64{x + (w-160*k)/2 + px*k, y + (h-90*k)/2 + py*k}
	}
	fx, fy := 0.5, 0.5
	switch port {
	case "in", "left":
		fx = 0
	case "right":
		fx = 1
	case "top":
		fy = 0
	case "bottom":
		fy = 1
	case "out":
		if isPump(e.kind) {
			fy = 0 // the discharge points up
		} else {
			fx = 1
		}
	}
	return [2]float64{x + fx*w, y + fy*h}
}

// unpipedWarnings names each pump and valve of the screen (units expanded)
// that no pipe is anchored to or drawn through.
func unpipedWarnings(file string, raw []byte, own map[string]ScreenComponent) []string {
	var m struct {
		Equipment []unpipedEquip `json:"equipment"`
		Pipes     []struct {
			Points  [][]float64 `json:"points"`
			Routing string      `json:"routing"`
			From    *pipeEnd    `json:"from"`
			To      *pipeEnd    `json:"to"`
		} `json:"pipes"`
	}
	if json.Unmarshal(raw, &m) != nil || len(m.Pipes) == 0 {
		return nil
	}
	byID := map[string]unpipedEquip{}
	for i, e := range m.Equipment {
		e.kind = e.Component
		if c, ok := own[e.Component]; ok && c.Like != "" {
			e.kind, e.ports = c.Like, c.Ports
		}
		m.Equipment[i], byID[e.ID] = e, e
	}
	anchored := map[string]bool{}
	var runs [][][2]float64
	for _, p := range m.Pipes {
		var pts [][2]float64
		end := func(a *pipeEnd) {
			if a == nil || a.Equip == "" {
				return
			}
			anchored[a.Equip] = true
			if e, ok := byID[a.Equip]; ok {
				pts = append(pts, e.anchor(a.Port))
			}
		}
		end(p.From)
		for _, q := range p.Points {
			if len(q) == 2 {
				pts = append(pts, [2]float64{q[0], q[1]})
			}
		}
		end(p.To)
		if p.Routing == "orthogonal" || p.Routing == "auto" {
			pts = orthogonalRun(pts)
		}
		runs = append(runs, pts)
	}
	var out []string
	for _, e := range m.Equipment {
		if (!isPump(e.kind) && e.kind != "Valve") || anchored[e.ID] {
			continue
		}
		w, h := e.box()
		if runsMeet(runs, e.X-unpipedSlack, e.Y-unpipedSlack, e.X+w+unpipedSlack, e.Y+h+unpipedSlack) {
			continue
		}
		out = append(out, fmt.Sprintf("%s: %s is a %s at x %g, y %g that no pipe meets, so it stands beside the line: anchor a pipe to its ports (\"from\" or \"to\": {\"equip\": %q, \"port\": \"in\"}) or draw one through it (check: disable: [%s] switches this off)", file, e.ID, e.kind, e.X, e.Y, e.ID, MimicUnpipedRule))
	}
	return out
}

// orthogonalRun is hmi mimic.ts orthogonalPoints: an L between two points
// that share neither x nor y.
func orthogonalRun(pts [][2]float64) [][2]float64 {
	if len(pts) < 2 {
		return pts
	}
	out := [][2]float64{pts[0]}
	var last byte
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		if a[0] == b[0] || a[1] == b[1] {
			out = append(out, b)
			if a != b {
				last = 'h'
				if a[0] == b[0] {
					last = 'v'
				}
			}
			continue
		}
		first := last
		if first == 0 {
			first = 'v'
			if math.Abs(b[0]-a[0]) >= math.Abs(b[1]-a[1]) {
				first = 'h'
			}
		}
		if first == 'h' {
			out, last = append(out, [2]float64{b[0], a[1]}, b), 'v'
		} else {
			out, last = append(out, [2]float64{a[0], b[1]}, b), 'h'
		}
	}
	return out
}

// runsMeet reports whether any segment of the runs touches the rectangle.
func runsMeet(runs [][][2]float64, x0, y0, x1, y1 float64) bool {
	for _, run := range runs {
		for i := 1; i < len(run); i++ {
			// Clip the segment to the rectangle (Liang-Barsky).
			a, b := run[i-1], run[i]
			t0, t1 := 0.0, 1.0
			clip := func(p, q float64) bool {
				if p == 0 {
					return q >= 0
				}
				if r := q / p; p < 0 {
					t0 = math.Max(t0, r)
				} else {
					t1 = math.Min(t1, r)
				}
				return t0 <= t1
			}
			dx, dy := b[0]-a[0], b[1]-a[1]
			if clip(-dx, a[0]-x0) && clip(dx, x1-a[0]) && clip(-dy, a[1]-y0) && clip(dy, y1-a[1]) {
				return true
			}
		}
	}
	return false
}
