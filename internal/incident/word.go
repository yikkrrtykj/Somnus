package incident

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A report as a Word file: the same words and charts as on the page. It is
// written with the standard library alone, headings as headings and tables as
// tables, so that it can be edited; the charts are pictures.

const (
	pageWidth = 9356 // between the margins, in twentieths of a point
	emuPixel  = 9283 // of a picture's pixel: pictureWidth fills the page
	wordInk   = "000000"
	wordFill  = "F2F2F2"
)

type word struct {
	b      bytes.Buffer
	images [][]byte
	err    error
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (d *word) f(format string, args ...any) { fmt.Fprintf(&d.b, format, args...) }

type run struct {
	text  string
	size  int // half points
	color string
	bold  bool
}

func (r run) xml() string {
	p := ""
	if r.bold {
		p += "<w:b/>"
	}
	if r.color != "" {
		p += `<w:color w:val="` + r.color + `"/>`
	}
	if r.size > 0 {
		p += fmt.Sprintf(`<w:sz w:val="%d"/><w:szCs w:val="%d"/>`, r.size, r.size)
	}
	// A line somebody broke stays broken.
	return "<w:r><w:rPr>" + p + `</w:rPr><w:t xml:space="preserve">` + strings.ReplaceAll(esc(r.text), "&#xA;", `</w:t><w:br/><w:t xml:space="preserve">`) + "</w:t></w:r>"
}

// para is a paragraph; more are properties of it.
func para(more string, runs ...run) string {
	s := "<w:p><w:pPr>" + more + "</w:pPr>"
	for _, r := range runs {
		s += r.xml()
	}
	return s + "</w:p>"
}

func space(before, after int) string {
	return fmt.Sprintf(`<w:spacing w:before="%d" w:after="%d"/>`, before, after)
}

// picture is a paragraph with a picture of w by h pixels.
func (d *word) picture(raw []byte, err error, w, h int, more, about string) string {
	if err != nil {
		d.err = err
		return para("")
	}
	d.images = append(d.images, raw)
	n := len(d.images)
	cx, cy := w*emuPixel, h*emuPixel
	return "<w:p><w:pPr>" + more + fmt.Sprintf(`</w:pPr><w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0"><wp:extent cx="%d" cy="%d"/><wp:docPr id="%d" name="chart%d" descr="%s"/><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic><pic:nvPicPr><pic:cNvPr id="%d" name="chart%d.png"/><pic:cNvPicPr/></pic:nvPicPr><pic:blipFill><a:blip r:embed="img%d"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill><pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`,
		cx, cy, n, n, esc(about), n, n, n, cx, cy)
}

type tile struct {
	body string // paragraphs
	fill string
}

// table writes a table, ruled or not.
func (d *word) table(widths []int, pad int, rows [][]tile, ruled, head bool) {
	total := 0
	for _, w := range widths {
		total += w
	}
	d.f(`<w:tbl><w:tblPr><w:tblW w:w="%d" w:type="dxa"/><w:jc w:val="center"/>`, total)
	if ruled {
		d.f(`<w:tblBorders>`)
		for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
			d.f(`<w:%s w:val="single" w:sz="4" w:space="0" w:color="%s"/>`, side, wordInk)
		}
		d.f(`</w:tblBorders>`)
	}
	d.f(`<w:tblLayout w:type="fixed"/><w:tblCellMar><w:top w:w="%d" w:type="dxa"/><w:left w:w="90" w:type="dxa"/><w:bottom w:w="%d" w:type="dxa"/><w:right w:w="90" w:type="dxa"/></w:tblCellMar></w:tblPr><w:tblGrid>`, pad, pad)
	for _, w := range widths {
		d.f(`<w:gridCol w:w="%d"/>`, w)
	}
	d.f(`</w:tblGrid>`)
	for i, r := range rows {
		d.f(`<w:tr><w:trPr><w:cantSplit/>`)
		if head && i == 0 {
			d.f(`<w:tblHeader/>`)
		}
		d.f(`</w:trPr>`)
		for k, c := range r {
			d.f(`<w:tc><w:tcPr><w:tcW w:w="%d" w:type="dxa"/>`, widths[k])
			if c.fill != "" {
				d.f(`<w:shd w:val="clear" w:color="auto" w:fill="%s"/>`, c.fill)
			}
			d.f(`<w:vAlign w:val="center"/></w:tcPr>%s</w:tc>`, c.body)
		}
		d.f(`</w:tr>`)
	}
	d.f(`</w:tbl>`)
}

// wide is about how wide a text is, a Latin letter counting one.
func wide(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0x2E80 {
			n++
		}
	}
	return n
}

const longCell = 24 // a column with a wider text is set to the left

// columns shares the page among the columns by what is in them.
func columns(t Table) (widths []int, left []bool) {
	var need []int
	for _, r := range append([][]string{t.Head}, t.Rows...) {
		for k, c := range r {
			if k == len(need) {
				need, left = append(need, 8), append(left, false)
			}
			need[k] = max(need[k], min(wide(c), 44))
			left[k] = left[k] || wide(c) > longCell
		}
	}
	sum := 0
	for _, n := range need {
		sum += n + 2
	}
	rest := pageWidth
	for k, n := range need {
		need[k] = pageWidth * (n + 2) / max(1, sum)
		rest -= need[k]
	}
	if len(need) > 0 {
		need[len(need)-1] += rest
	}
	return need, left
}

const (
	centred    = `<w:jc w:val="center"/>`
	withNext   = `<w:keepNext/>`
	small      = 19 // half points
	sentence   = `<w:spacing w:before="0" w:after="60" w:line="360" w:lineRule="auto"/><w:ind w:firstLineChars="200" w:firstLine="420"/>`
	labelWidth = 1560
)

// caption stands over a table or under a chart.
func (d *word) caption(s, more string) {
	if s != "" {
		d.b.WriteString(para(more+centred, run{text: s, size: small, bold: true}))
	}
}

// sheet writes a ruled table.
func (d *word) sheet(t Table) {
	d.caption(t.Title, withNext+space(120, 60))
	var rows [][]tile
	if t.Head == nil {
		widths := []int{}
		if len(t.Rows) > 0 {
			pairs := max(1, len(t.Rows[0])/2)
			for range pairs {
				widths = append(widths, labelWidth, pageWidth/pairs-labelWidth)
			}
		}
		for _, list := range t.Rows {
			r := make([]tile, len(widths))
			for k := range r {
				x := run{size: small}
				if k < len(list) {
					x.text = list[k]
				}
				if r[k].body = para(space(0, 0), x); k%2 == 0 {
					r[k] = tile{para(space(0, 0)+centred, x), wordFill}
				}
			}
			rows = append(rows, r)
		}
		if len(rows) > 0 {
			d.table(widths, 50, rows, true, false)
		}
		return
	}
	widths, left := columns(t)
	head := make([]tile, len(widths))
	for k := range head {
		x := run{size: small, bold: true}
		if k < len(t.Head) {
			x.text = t.Head[k]
		}
		head[k] = tile{para(space(0, 0)+centred, x), wordFill}
	}
	rows = append(rows, head)
	for _, list := range t.Rows {
		r := make([]tile, len(widths))
		for k := range r {
			x, side := run{size: small}, centred
			if k < len(list) {
				x.text = list[k]
			}
			if left[k] {
				side = ""
			}
			r[k].body = para(space(0, 0)+side, x)
		}
		rows = append(rows, r)
	}
	d.table(widths, 50, rows, true, true)
}

// chart draws a chart with its caption below.
func (d *word) chart(p Plot, c Chart) {
	title := p.Title
	if c.Unit != "" {
		title += " (" + c.Unit + ")"
	}
	if c.Kind == ChartLines {
		if len(c.Values) > 1 {
			var runs []run
			for i, n := range p.Names {
				k := colLines[i%len(colLines)]
				runs = append(runs, run{text: "━ ", size: 18, color: fmt.Sprintf("%02X%02X%02X", k[0], k[1], k[2])}, run{text: n + "    ", size: 18})
			}
			d.b.WriteString(para(withNext+space(160, 20)+centred, runs...))
		} else {
			d.b.WriteString(para(withNext + space(80, 0)))
		}
		raw, err := c.drawLines()
		d.b.WriteString(d.picture(raw, err, pictureWidth, 150, withNext+space(0, 0), title))
	} else {
		d.b.WriteString(para(withNext + space(80, 0)))
		strip := (stripWidth + 14) * pageWidth / pictureWidth
		var rows [][]tile
		for i, s := range c.Strips {
			name := ""
			if i < len(p.Names) {
				name = p.Names[i]
			}
			raw, err := c.drawStrip(s)
			rows = append(rows, []tile{{body: para(withNext+space(0, 0), run{text: name, size: 18})}, {body: d.picture(raw, err, stripWidth, 16, withNext+space(0, 0), name)}})
		}
		raw, err := c.drawTimes()
		rows = append(rows, []tile{{body: para(withNext + space(0, 0))}, {body: d.picture(raw, err, stripWidth, 12, withNext+space(0, 0), "")}})
		d.table([]int{pageWidth - strip, strip}, 20, rows, false, false)
	}
	d.caption(title, space(60, 120))
}

// Word writes a report as a Word file. saved is when it was saved.
func Word(t Text, charts []Chart, saved time.Time) ([]byte, error) {
	t = t.mapped(short)
	d := &word{}
	d.b.WriteString(para(`<w:pStyle w:val="Title"/>`, run{text: t.Title}))
	if t.Info != nil {
		d.sheet(*t.Info)
	}
	for _, s := range t.Sections {
		d.b.WriteString(para(`<w:pStyle w:val="Heading1"/>`, run{text: s.Title}))
		for _, l := range s.Lines {
			d.b.WriteString(para(sentence, run{text: l}))
		}
		for _, x := range s.Tables {
			d.sheet(x)
		}
		for _, p := range s.Plots {
			if i := slices.IndexFunc(charts, func(c Chart) bool { return c.ID == p.Chart }); i >= 0 {
				d.chart(p, charts[i])
			}
		}
	}
	if d.err != nil {
		return nil, d.err
	}
	return d.zip(t.Title, saved)
}

const wordNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"`

const wordStyles = `<w:styles ` + wordNS + `><w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Microsoft YaHei" w:hAnsi="Microsoft YaHei" w:eastAsia="Microsoft YaHei" w:cs="Arial"/><w:color w:val="` + wordInk + `"/><w:sz w:val="21"/><w:szCs w:val="21"/><w:lang w:val="en-US" w:eastAsia="zh-CN"/></w:rPr></w:rPrDefault><w:pPrDefault/></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Title"><w:name w:val="Title"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr><w:spacing w:before="120" w:after="240"/><w:jc w:val="center"/></w:pPr><w:rPr><w:b/><w:sz w:val="36"/><w:szCs w:val="36"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:spacing w:before="280" w:after="100"/><w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:b/><w:sz w:val="26"/><w:szCs w:val="26"/></w:rPr></w:style></w:styles>`

// field is a number that Word fills in.
func field(name string) string {
	const size = `<w:r><w:rPr><w:sz w:val="18"/></w:rPr>`
	return size + `<w:fldChar w:fldCharType="begin"/></w:r>` + size + `<w:instrText xml:space="preserve"> ` + name + ` </w:instrText></w:r>` + size + `<w:fldChar w:fldCharType="separate"/></w:r>` + size + `<w:t>1</w:t></w:r>` + size + `<w:fldChar w:fldCharType="end"/></w:r>`
}

func (d *word) zip(title string, saved time.Time) ([]byte, error) {
	const head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	const rel = `http://schemas.openxmlformats.org/officeDocument/2006/relationships/`
	links := `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="styles" Type="` + rel + `styles" Target="styles.xml"/><Relationship Id="footer" Type="` + rel + `footer" Target="footer1.xml"/>`
	for i := range d.images {
		links += fmt.Sprintf(`<Relationship Id="img%d" Type="%simage" Target="media/chart%d.png"/>`, i+1, rel, i+1)
	}
	at := saved.UTC().Format(time.RFC3339)
	files := []struct{ name, body string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/>` +
			`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
			`<Override PartName="/word/footer1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"/><Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="doc" Type="` + rel + `officeDocument" Target="word/document.xml"/><Relationship Id="core" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>`},
		{"docProps/core.xml", `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><dc:title>` + esc(title) + `</dc:title><dc:creator>Somnus</dc:creator><dcterms:created xsi:type="dcterms:W3CDTF">` + at + `</dcterms:created></cp:coreProperties>`},
		{"word/document.xml", `<w:document ` + wordNS + `><w:body>` + d.b.String() + `<w:sectPr><w:footerReference w:type="default" r:id="footer"/><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1361" w:right="1275" w:bottom="1247" w:left="1275" w:header="567" w:footer="624" w:gutter="0"/></w:sectPr></w:body></w:document>`},
		{"word/styles.xml", wordStyles},
		{"word/footer1.xml", `<w:ftr ` + wordNS + `><w:p><w:pPr><w:jc w:val="center"/></w:pPr>` + field("PAGE") + run{text: " / ", size: 18}.xml() + field("NUMPAGES") + `</w:p></w:ftr>`},
		{"word/_rels/document.xml.rels", links + `</Relationships>`},
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	add := func(name string, body []byte) error {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: saved})
		if err == nil {
			_, err = w.Write(body)
		}
		return err
	}
	for _, f := range files {
		if err := add(f.name, []byte(head+f.body)); err != nil {
			return nil, err
		}
	}
	for i, raw := range d.images {
		if err := add(fmt.Sprintf("word/media/chart%d.png", i+1), raw); err != nil {
			return nil, err
		}
	}
	err := z.Close()
	return out.Bytes(), err
}
