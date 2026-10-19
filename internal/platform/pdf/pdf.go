// Package pdf: penulis PDF teks sederhana (Helvetica, A4/struk) untuk struk & ekspor tanpa dependensi luar.
package pdf

import (
	"bytes"
	"fmt"
	"strings"
)

type Line struct {
	Text string
	Bold bool
	Size float64 // default 10
}

// Document: halaman-halaman berisi baris teks dari atas ke bawah.
type Document struct {
	Width, Height float64 // pt
	Margin        float64
	pages         [][]Line
}

func New(width, height float64) *Document {
	return &Document{Width: width, Height: height, Margin: 28}
}

// A4 dalam pt.
func A4() *Document { return New(595, 842) }

func (d *Document) linesPerPage(size float64) int {
	return int((d.Height - 2*d.Margin) / (size * 1.4))
}

// Add menambah baris; berpindah halaman otomatis.
func (d *Document) Add(lines ...Line) {
	for _, l := range lines {
		if l.Size == 0 {
			l.Size = 10
		}
		if len(d.pages) == 0 || len(d.pages[len(d.pages)-1]) >= d.linesPerPage(10) {
			d.pages = append(d.pages, nil)
		}
		d.pages[len(d.pages)-1] = append(d.pages[len(d.pages)-1], l)
	}
}

// ascii: PDF font standar memakai WinAnsi; karakter di luar Latin-1 diganti.
func ascii(s string) string {
	r := strings.NewReplacer("•", "*", "–", "-", "—", "-", "’", "'", "‘", "'", "“", "\"", "”", "\"", "…", "...", "·", "-")
	s = r.Replace(s)
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == '(' || c == ')' || c == '\\':
			b.WriteByte('\\')
			b.WriteRune(c)
		case c < 32:
		case c < 256:
			b.WriteByte(byte(c))
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

func (d *Document) Bytes() []byte {
	if len(d.pages) == 0 {
		d.pages = [][]Line{{}}
	}
	var objs []string
	// 1 catalog, 2 pages, 3 font, 4 font bold, lalu (page, content) per halaman.
	n := len(d.pages)
	kids := make([]string, n)
	for i := range d.pages {
		kids[i] = fmt.Sprintf("%d 0 R", 5+2*i)
	}
	objs = append(objs,
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	for i, page := range d.pages {
		var c bytes.Buffer
		y := d.Height - d.Margin
		for _, l := range page {
			y -= l.Size * 1.4
			font := "F1"
			if l.Bold {
				font = "F2"
			}
			fmt.Fprintf(&c, "BT /%s %.1f Tf %.1f %.1f Td (%s) Tj ET\n", font, l.Size, d.Margin, y, ascii(l.Text))
		}
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>",
				d.Width, d.Height, 6+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", c.Len(), c.String()))
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return out.Bytes()
}
