package lecture

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

const MaxPDFSize = 1_500_000

// Встроенные шрифты и таблицы ширины fpdf используют BMP.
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

// В PDF нет движка TeX. Оставляем короткие формулы в линейной записи.
// Пробел перед закрывающим знаком исключает обычные цены вроде «$5 и $7».
var inlineMath = regexp.MustCompile(`\$[^$\s](?:[^$]*[^$\s])?\$`)
var mathText = strings.NewReplacer(
	`\mathbb{R}`, "R", `\ldots`, "...", `\cdots`, "...",
	`\times`, "×", `\cdot`, "·", `\leq`, "≤", `\geq`, "≥", `\neq`, "≠",
)

func noteLine(line string) string {
	line = strings.ReplaceAll(line, "**", "")
	line = inlineMath.ReplaceAllStringFunc(line, func(formula string) string {
		return mathText.Replace(formula[1 : len(formula)-1])
	})
	return printable(line)
}

func PDF(title, notes string) ([]byte, error) {
	title = printable(title)
	if title == "" || strings.TrimSpace(notes) == "" {
		return nil, errors.New("нет заголовка или конспекта")
	}
	doc := fpdf.New("P", "mm", "A4", "")
	doc.SetMargins(22, 20, 22)
	doc.SetCellMargin(0)
	doc.SetAutoPageBreak(false, 0)
	doc.SetTitle(title, true)
	doc.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	doc.AddUTF8FontFromBytes("Go", "B", gobold.TTF)
	if doc.Err() {
		return nil, doc.Error()
	}
	const left = 22.0
	const width = 166.0
	doc.SetHeaderFunc(func() {
		doc.SetFillColor(16, 123, 111)
		doc.Rect(left, 17, 2, 4.5, "F")
		doc.SetFont("Go", "B", 9)
		doc.SetTextColor(16, 110, 101)
		doc.Text(left+5, 20.6, "КОНСПЕКТ ЛЕКЦИИ")
		doc.SetDrawColor(192, 211, 211)
		doc.Line(left, 25, 188, 25)
		doc.SetXY(left, 31)
	})
	doc.SetFooterFunc(func() {
		doc.SetDrawColor(192, 211, 211)
		doc.Line(left, 276, 188, 276)
		doc.SetTextColor(64, 91, 107)
		doc.SetFont("Go", "", 9)
		doc.Text(left, 283, "Конспект составлен по аудиозаписи")
		doc.Text(180, 283, fmt.Sprintf("%02d", doc.PageNo()))
	})
	doc.AddPage()
	write := func(text, style string, size, height, keep float64, r, g, b int) {
		doc.SetFont("Go", style, size)
		lines := doc.SplitText(text, width)
		if len(lines) == 0 {
			return
		}
		space := float64(len(lines))*height + keep
		if doc.GetY()+space > 269 && space <= 238 {
			doc.AddPage()
		}
		for _, line := range lines {
			if doc.GetY()+height > 269 {
				doc.AddPage()
			}
			doc.SetFont("Go", style, size)
			doc.SetTextColor(r, g, b)
			doc.Text(left, doc.GetY()+height*0.74, line)
			doc.Ln(height)
		}
	}
	write(title, "B", 23, 10, 14, 19, 44, 66)
	doc.Ln(4)
	first := true
	heading := 0
	for _, s := range strings.Split(notes, "\n") {
		s = noteLine(s)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "#") {
			heading++
			doc.Ln(3)
			write(fmt.Sprintf("%02d   %s", heading, strings.TrimSpace(strings.TrimLeft(s, "#"))), "B", 13, 7.4, 15, 12, 104, 97)
			doc.Ln(1)
		} else if first && heading == 0 {
			write(s, "", 13, 6.6, 0, 40, 70, 91)
		} else {
			write(s, "", 11.5, 5.9, 0, 30, 46, 60)
		}
		if !strings.HasPrefix(s, "#") {
			first = false
			doc.Ln(2)
		}
	}
	if first {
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
