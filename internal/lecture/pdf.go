package lecture

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"unicode"

	"codeberg.org/go-fonts/liberation/liberationsansbold"
	"codeberg.org/go-fonts/liberation/liberationsansregular"
	"github.com/go-pdf/fpdf"
)

const (
	MaxPDFSize = 1_500_000
	margin     = 58.0
	textWidth  = 595.28 - 2*margin // A4 в пунктах
	bodySize   = 12.0
	leading    = 18.0
)

func printable(text string) string {
	text = strings.Map(func(r rune) rune {
		if r > 0xffff {
			return '?'
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

type span struct {
	text  string
	math  *formula
	width float64
}

type line struct {
	spans               []span
	width, above, below float64
}

func (l *line) add(s span) {
	l.width += s.width
	if s.math != nil {
		l.above = max(l.above, s.math.above+2)
		l.below = max(l.below, s.math.below+2)
	} else if n := len(l.spans); n > 0 && l.spans[n-1].math == nil {
		l.spans[n-1].text += s.text
		l.spans[n-1].width += s.width
		return
	}
	l.spans = append(l.spans, s)
}

var (
	blockMath  = regexp.MustCompile(`(?s)\$\$(.+?)\$\$|\\\[(.+?)\\\]`)
	inlineMath = regexp.MustCompile(`\\\(.+?\\\)|\$[^$\s](?:[^$]*[^$\s])?\$`)
)

func (doc *document) textSpan(text string) span {
	return span{text: text, width: doc.GetStringWidth(text)}
}

func (doc *document) mathSpan(tex string, display bool) span {
	tex = strings.TrimSpace(tex)
	if f := typeset(tex, display); f != nil {
		return span{math: f, width: f.width}
	}
	// Сохраняем исходную запись, если модель прислала неполное выражение.
	return doc.textSpan(tex)
}

func (doc *document) wrap(text string) []line {
	// Сначала выделяем формулы, чтобы не разрывать их по внутренним пробелам.
	// В printable уже удалены все управляющие символы, включая нулевой.
	var forms []span
	text = inlineMath.ReplaceAllStringFunc(text, func(token string) string {
		n := 1
		if token[0] == '\\' {
			n = 2
		}
		forms = append(forms, doc.mathSpan(token[n:len(token)-n], false))
		return "\x00"
	})
	space := doc.textSpan(" ")
	var lines []line
	var row line
	flush := func() {
		if len(row.spans) > 0 {
			lines = append(lines, row)
			row = line{}
		}
	}
	for _, word := range strings.Fields(text) {
		var pieces []span
		width := 0.0
		for i, t := range strings.Split(word, "\x00") {
			if i > 0 {
				pieces = append(pieces, forms[0])
				width += forms[0].width
				forms = forms[1:]
			}
			if t != "" {
				s := doc.textSpan(t)
				pieces = append(pieces, s)
				width += s.width
			}
		}
		if row.width+space.width+width > textWidth {
			flush()
		}
		if len(row.spans) > 0 {
			row.add(space)
		}
		for _, s := range pieces {
			if s.math == nil && s.width > textWidth {
				flush()
				for _, part := range doc.SplitText(s.text, textWidth) {
					flush()
					row.add(doc.textSpan(part))
				}
				continue
			}
			if row.width+s.width > textWidth {
				flush()
			}
			row.add(s)
		}
	}
	flush()
	return lines
}

type document struct {
	*fpdf.Fpdf
	y float64
}

func (doc *document) page() {
	doc.AddPage()
	doc.y = margin
}

func (doc *document) paragraph(text string, heading bool) {
	doc.SetFont("Liberation", "", bodySize)
	gap, keep := 7.0, 0.0
	if heading {
		doc.SetFont("Liberation", "B", 13)
		gap, keep = 14, 2*leading
	}
	rows := doc.wrap(text)
	height := func(l line) float64 { return max(13, l.above) + max(5, l.below) }
	// Заголовок переносим вместе с началом следующего абзаца.
	total := gap + keep
	for i, l := range rows {
		if !heading && i == 2 {
			break
		}
		total += height(l)
	}
	_, bottom := doc.GetPageSize()
	bottom -= margin
	if doc.y+total > bottom && total <= bottom-margin {
		doc.page()
	}
	if doc.y > margin {
		doc.y += gap
	}
	for i, l := range rows {
		needed := height(l)
		if i == len(rows)-2 {
			needed += height(rows[i+1])
		}
		if doc.y+needed > bottom {
			doc.page()
		}
		x, y := margin, doc.y+max(13, l.above)
		for _, s := range l.spans {
			if s.math != nil {
				s.math.draw(doc.Fpdf, x, y)
			} else {
				doc.Text(x, y, s.text)
			}
			x += s.width
		}
		doc.y += height(l)
	}
}

func (doc *document) display(tex string) {
	s := doc.mathSpan(printable(tex), true)
	if s.math == nil {
		doc.paragraph(s.text, false)
		return
	}
	_, h := doc.GetPageSize()
	if doc.y+12+s.math.above+s.math.below > h-margin {
		doc.page()
	}
	doc.y += 9 + s.math.above
	s.math.draw(doc.Fpdf, margin+(textWidth-s.width)/2, doc.y)
	doc.y += s.math.below + 3
}

func newDocument() *document {
	doc := document{Fpdf: fpdf.New("P", "pt", "A4", "")}
	doc.SetMargins(margin, margin, margin)
	doc.SetCellMargin(0)
	doc.SetAutoPageBreak(false, 0)
	doc.AddUTF8FontFromBytes("Liberation", "", liberationsansregular.TTF)
	doc.AddUTF8FontFromBytes("Liberation", "B", liberationsansbold.TTF)
	return &doc
}

func PDF(title, notes string) ([]byte, error) {
	title = printable(title)
	if title == "" || strings.TrimSpace(notes) == "" {
		return nil, errors.New("нет заголовка или конспекта")
	}
	doc := newDocument()
	doc.SetTitle(title, true)
	if doc.Err() {
		return nil, doc.Error()
	}
	doc.page()
	doc.SetFont("Liberation", "B", 17)
	for _, t := range doc.SplitText(title, textWidth) {
		_, h := doc.GetPageSize()
		if doc.y+24 > h-margin {
			doc.page()
		}
		doc.Text(margin, doc.y+18, t)
		doc.y += 24
	}
	doc.y += 6

	body := false
	write := func(block string) {
		for _, s := range strings.Split(block, "\n") {
			s = printable(strings.ReplaceAll(s, "**", ""))
			heading := strings.HasPrefix(s, "#")
			s = strings.TrimSpace(strings.TrimLeft(s, "#"))
			if s == "" {
				continue
			}
			doc.paragraph(s, heading)
			body = body || !heading
		}
	}
	pos := 0
	for _, i := range blockMath.FindAllStringIndex(notes, -1) {
		write(notes[pos:i[0]])
		doc.display(notes[i[0]+2 : i[1]-2])
		body = true
		pos = i[1]
	}
	write(notes[pos:])
	if !body {
		return nil, errors.New("в конспекте нет текста")
	}
	var b bytes.Buffer
	if err := doc.Output(&b); err != nil {
		return nil, err
	}
	if b.Len() > MaxPDFSize {
		return nil, errors.New("размер PDF превышает 1,5 МБ")
	}
	return b.Bytes(), nil
}
