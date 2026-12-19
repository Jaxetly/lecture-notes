package lecture

import (
	"encoding/xml"
	"fmt"
	"math"
	"strings"

	"github.com/d2lang/mathjax-go"
	"github.com/go-pdf/fpdf"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	"golang.org/x/image/math/fixed"
)

// MathJax задаёт координаты в тысячных долях em. Нулевая ось Y
// совпадает с базовой линией текста, в том числе у дробей и индексов.
type formula struct {
	width, above, below, scale float64
	paths                      []rasterx.Path
}

func typeset(tex string, display bool) (result *formula) {
	// Ошибка в одной формуле не должна прервать выдачу конспекта.
	defer func() {
		if recover() != nil {
			result = nil
		}
	}()
	if len(tex) > 2048 || strings.Count(tex, "{") > 128 {
		return nil
	}
	opts := mathjax.DefaultOptions()
	opts.Display = display
	svg, err := mathjax.RenderWithOptions(tex, opts)
	if err != nil || len(svg) > 2_000_000 || strings.Contains(svg, "data-mjx-error") {
		return nil
	}
	var root svgNode
	if xml.Unmarshal([]byte(svg), &root) != nil {
		return nil
	}
	var left, top, w, h float64
	if n, _ := fmt.Sscan(root.ViewBox, &left, &top, &w, &h); n != 4 || !(w > 0 && h > 0 && w < 500000 && h < 50000) {
		return nil
	}
	f := &formula{}
	if !root.appendPaths(f, rasterx.Identity.Translate(-left, 0)) || len(f.paths) == 0 {
		return nil
	}
	// Не даём длинному выражению выйти за границу набора.
	size := 13.0
	if display {
		size = 14
	}
	f.scale = min(size/1000, (textWidth-8)/w, 120/h)
	f.width = w * f.scale
	f.above = max(0, -top) * f.scale
	f.below = max(0, top+h) * f.scale
	return f
}

// Читаем только геометрию, которую выдаёт MathJax без кэша глифов.
// Никакой разметки или команд из исходной строки в PDF не вставляем.
type svgNode struct {
	XMLName   xml.Name
	ViewBox   string    `xml:"viewBox,attr"`
	Transform string    `xml:"transform,attr"`
	D         string    `xml:"d,attr"`
	X         float64   `xml:"x,attr"`
	Y         float64   `xml:"y,attr"`
	Width     string    `xml:"width,attr"`
	Height    string    `xml:"height,attr"`
	Nodes     []svgNode `xml:",any"`
}

func (n *svgNode) appendPaths(f *formula, m rasterx.Matrix2D) bool {
	for s := n.Transform; s != ""; {
		cmd, args, ok := strings.Cut(s, "(")
		if !ok {
			return false
		}
		values, rest, ok := strings.Cut(args, ")")
		if !ok {
			return false
		}
		s = strings.TrimSpace(rest)
		var x, y float64
		count, _ := fmt.Sscan(strings.ReplaceAll(values, ",", " "), &x, &y)
		if count < 1 || math.IsNaN(x+y) || math.IsInf(x+y, 0) {
			return false
		}
		switch strings.TrimSpace(cmd) {
		case "translate":
			m = m.Translate(x, y)
		case "scale":
			if count == 1 {
				y = x
			}
			m = m.Scale(x, y)
		default:
			return false
		}
	}
	var p rasterx.Path
	a := rasterx.MatrixAdder{Adder: &p, M: m}
	switch n.XMLName.Local {
	case "svg", "g":
		for i := range n.Nodes {
			if !n.Nodes[i].appendPaths(f, m) {
				return false
			}
		}
		return true
	case "path":
		c := oksvg.PathCursor{ErrorMode: oksvg.StrictErrorMode}
		if c.CompilePath(n.D) != nil {
			return false
		}
		c.Path.AddTo(&a)
	case "rect": // Черты дробей и корней.
		var w, h float64
		if _, err := fmt.Sscan(n.Width, &w); err != nil {
			return false
		}
		if _, err := fmt.Sscan(n.Height, &h); err != nil {
			return false
		}
		point := func(x, y float64) fixed.Point26_6 {
			return fixed.Point26_6{X: fixed.Int26_6(x * 64), Y: fixed.Int26_6(y * 64)}
		}
		a.Start(point(n.X, n.Y))
		a.Line(point(n.X+w, n.Y))
		a.Line(point(n.X+w, n.Y+h))
		a.Line(point(n.X, n.Y+h))
		a.Stop(true)
	default:
		return false
	}
	f.paths = append(f.paths, p)
	return true
}

// pdfPen реализует rasterx.Adder. Символы остаются векторными при печати.
type pdfPen struct {
	doc         *fpdf.Fpdf
	x, y, scale float64
}

func (p pdfPen) point(v fixed.Point26_6) (float64, float64) {
	return p.x + float64(v.X)*p.scale, p.y + float64(v.Y)*p.scale
}

func (p pdfPen) Start(v fixed.Point26_6) { p.doc.MoveTo(p.point(v)) }

func (p pdfPen) Line(v fixed.Point26_6) { p.doc.LineTo(p.point(v)) }

func (p pdfPen) Stop(close bool) {
	if close {
		p.doc.ClosePath()
	}
}

func (p pdfPen) CubeBezier(a, b, c fixed.Point26_6) {
	x1, y1 := p.point(a)
	x2, y2 := p.point(b)
	x3, y3 := p.point(c)
	p.doc.CurveBezierCubicTo(x1, y1, x2, y2, x3, y3)
}

func (p pdfPen) QuadBezier(control, end fixed.Point26_6) {
	// В PDF квадратичную кривую задаём эквивалентной кубической.
	x0, y0 := p.doc.GetXY()
	cx, cy := p.point(control)
	x, y := p.point(end)
	p.doc.CurveBezierCubicTo((x0+2*cx)/3, (y0+2*cy)/3, (x+2*cx)/3, (y+2*cy)/3, x, y)
}

func (f *formula) draw(doc *fpdf.Fpdf, x, y float64) {
	pen := pdfPen{doc, x, y, f.scale / 64}
	for _, path := range f.paths {
		path.AddTo(pen)
		doc.DrawPath("F")
	}
}
