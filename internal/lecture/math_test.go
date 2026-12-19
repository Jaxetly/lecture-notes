package lecture

import (
	"strings"
	"testing"
)

func TestMathLayout(t *testing.T) {
	for _, tex := range []string{
		`\mathbb{R}^n`, `c_1v_1 + \ldots + c_mv_m = 0`,
		`\frac{x^2}{\sqrt{y}}`, `\int_0^1 x^2\,dx`,
		`\begin{pmatrix}0 & -1 \\ 1 & 0\end{pmatrix}`,
		strings.Repeat("x+", 100) + "x",
	} {
		f := typeset(tex, true)
		if f == nil || len(f.paths) == 0 || f.width <= 0 || f.width > textWidth || f.above <= 0 {
			t.Fatalf("formula layout failed: %s", tex)
		}
	}
	if typeset(`\frac{1}{`, false) != nil {
		t.Fatal("incomplete fraction must use the text fallback")
	}
}

func TestMathInParagraph(t *testing.T) {
	doc := newDocument()
	doc.SetFont("Liberation", "", bodySize)
	rows := doc.wrap(`Цена $5 и $7. В $\mathbb{R}^n$ равенство \(v_1 + v_2 = v_3\).`)
	if len(rows) != 1 {
		t.Fatalf("expected one line, got %d", len(rows))
	}
	run := rows[0].spans
	if len(run) != 5 || run[0].text != "Цена $5 и $7. В " || run[1].math == nil || run[2].text != " равенство " || run[3].math == nil || run[4].text != "." {
		t.Fatalf("spans: %+v", run)
	}
	for _, row := range doc.wrap(strings.Repeat("Слово ", 16) + `$c_1v_1 + \ldots + c_mv_m = 0$.`) {
		if row.width > textWidth || row.spans[0].text == "." {
			t.Fatal("equation or punctuation wrapped incorrectly")
		}
	}
}

func TestPDFWithMath(t *testing.T) {
	for _, s := range []string{
		"Векторы $v_1$ и $v_2$.\n$$\n v_1 + v_2 = v_3\n$$",
		`\[\frac{x}{y}\]`,
		`Пропущена скобка $\frac{1}{$. Продолжение текста.`,
	} {
		t.Run(s, func(t *testing.T) {
			t.Parallel()
			data, err := PDF("Лекция", s)
			if err != nil || len(data) == 0 {
				t.Fatalf("PDF: %v", err)
			}
		})
	}
}
