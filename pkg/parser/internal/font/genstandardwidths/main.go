// Command genstandardwidths writes standardwidths_data.go from Adobe's Core 14
// AFM files, which hold the published metrics of the 14 standard fonts.
//
// Usage, from pkg/parser/internal/font:
//
//	go run ./genstandardwidths -afm <directory of .afm files> -out standardwidths_data.go
//
// The AFM files are not part of this repository. Adobe distributes them as
// "Core 14 AFM Files"; Apache PDFBox carries a copy under
// pdfbox/src/main/resources/org/apache/pdfbox/resources/afm.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// license is the notice that accompanies the AFM files. Its terms require that
// it is kept unmodified.
const license = "This file and the 14 PostScript(R) AFM files it accompanies may be used, " +
	"copied, and distributed for any purpose and without charge, with or without " +
	"modification, provided that all copyright notices are retained; that the AFM " +
	"files are not distributed without this file; that all modifications to this " +
	"file or any of the AFM files are prominently noted in the modified file(s); " +
	"and that this paragraph is not modified. Adobe Systems has no responsibility " +
	"or obligation to support the use of the AFM files."

// table is one set of widths in the output.
type table struct {
	// variable is the Go identifier of the widths array.
	variable string
	// font is the AFM file that supplies the widths.
	font string
	// sameAs names an AFM file that must hold identical widths, or is empty.
	sameAs string
}

// group is a set of fonts that share one list of glyph names.
type group struct {
	names   string
	comment string
	tables  []table
}

var groups = []group{
	{
		names:   "standardLatinGlyphNames",
		comment: "the glyph names of the Helvetica and Times families",
		tables: []table{
			{variable: "standardHelveticaWidths", font: "Helvetica", sameAs: "Helvetica-Oblique"},
			{variable: "standardHelveticaBoldWidths", font: "Helvetica-Bold", sameAs: "Helvetica-BoldOblique"},
			{variable: "standardTimesRomanWidths", font: "Times-Roman"},
			{variable: "standardTimesBoldWidths", font: "Times-Bold"},
			{variable: "standardTimesItalicWidths", font: "Times-Italic"},
			{variable: "standardTimesBoldItalicWidths", font: "Times-BoldItalic"},
		},
	},
	{
		names:   "standardSymbolGlyphNames",
		comment: "the glyph names of Symbol",
		tables:  []table{{variable: "standardSymbolWidths", font: "Symbol"}},
	},
	{
		names:   "standardDingbatsGlyphNames",
		comment: "the glyph names of ZapfDingbats",
		tables:  []table{{variable: "standardDingbatsWidths", font: "ZapfDingbats"}},
	},
}

type metrics struct {
	widths     map[string]int
	copyrights []string
}

func main() {
	dir := flag.String("afm", "", "directory that holds the Core 14 .afm files")
	out := flag.String("out", "standardwidths_data.go", "output file")
	flag.Parse()

	source, err := generate(*dir)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, source, 0o644); err != nil {
		log.Fatal(err)
	}
}

func generate(dir string) ([]byte, error) {
	loaded := map[string]metrics{}
	load := func(font string) (metrics, error) {
		if m, ok := loaded[font]; ok {
			return m, nil
		}
		m, err := readAFM(filepath.Join(dir, font+".afm"))
		if err != nil {
			return metrics{}, err
		}
		loaded[font] = m

		return m, nil
	}

	var body bytes.Buffer
	var copyrights []string
	for _, g := range groups {
		var names []string
		for _, t := range g.tables {
			m, err := load(t.font)
			if err != nil {
				return nil, err
			}
			fontNames := slices.Sorted(maps.Keys(m.widths))
			if names == nil {
				names = fontNames
				writeNames(&body, g, names)
			}
			if !slices.Equal(names, fontNames) {
				return nil, fmt.Errorf("%s: glyph names differ from the other fonts of %s", t.font, g.names)
			}
			if t.sameAs != "" {
				other, err := load(t.sameAs)
				if err != nil {
					return nil, err
				}
				if !maps.Equal(m.widths, other.widths) {
					return nil, fmt.Errorf("%s and %s: widths differ", t.font, t.sameAs)
				}
				copyrights = appendNew(copyrights, other.copyrights)
			}
			copyrights = appendNew(copyrights, m.copyrights)
			writeWidths(&body, t, names, m.widths)
		}
	}

	var file bytes.Buffer
	writeHeader(&file, copyrights)
	file.Write(body.Bytes())

	return format.Source(file.Bytes())
}

// readAFM returns the advance width of each glyph in an AFM file, by glyph
// name, and the file's copyright comments.
func readAFM(path string) (metrics, error) {
	file, err := os.Open(path)
	if err != nil {
		return metrics{}, err
	}
	defer file.Close()

	m := metrics{widths: map[string]int{}}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if notice, ok := strings.CutPrefix(line, "Comment Copyright"); ok {
			m.copyrights = append(m.copyrights, "Copyright"+strings.TrimRight(notice, " "))
			continue
		}
		if !strings.HasPrefix(line, "C ") {
			continue
		}
		name, width, err := parseCharMetrics(line)
		if err != nil {
			return metrics{}, fmt.Errorf("%s: %w", path, err)
		}
		m.widths[name] = width
	}
	if err := scanner.Err(); err != nil {
		return metrics{}, err
	}
	if len(m.widths) == 0 {
		return metrics{}, fmt.Errorf("%s: no character metrics", path)
	}

	return m, nil
}

// parseCharMetrics reads the glyph name and advance width from a line such as
// "C 65 ; WX 667 ; N A ; B 14 0 654 718 ;".
func parseCharMetrics(line string) (string, int, error) {
	name := ""
	width := -1
	for field := range strings.SplitSeq(line, ";") {
		key, value, _ := strings.Cut(strings.TrimSpace(field), " ")
		switch key {
		case "WX":
			parsed, err := strconv.Atoi(value)
			if err != nil {
				return "", 0, fmt.Errorf("width in %q: %w", line, err)
			}
			width = parsed
		case "N":
			name = value
		}
	}
	if name == "" || width < 0 || width > 0xfffe {
		return "", 0, fmt.Errorf("no glyph name or usable width in %q", line)
	}

	return name, width, nil
}

func appendNew(list, items []string) []string {
	for _, item := range items {
		if !slices.Contains(list, item) {
			list = append(list, item)
		}
	}

	return list
}

func writeHeader(w *bytes.Buffer, copyrights []string) {
	w.WriteString("// Code generated by genstandardwidths. DO NOT EDIT.\n//\n")
	w.WriteString("// Glyph advance widths of the standard 14 fonts, from Adobe's Core 14 AFM\n")
	w.WriteString("// files. This file is a modification of those AFM files: it holds only their\n")
	w.WriteString("// glyph names and advance widths, as Go data. The four Courier fonts are\n")
	w.WriteString("// omitted because every Courier glyph is 600 units wide.\n//\n")
	for _, notice := range copyrights {
		fmt.Fprintf(w, "// %s\n", notice)
	}
	w.WriteString("//\n")
	writeComment(w, license)
	w.WriteString("\npackage font\n\n")
}

func writeComment(w *bytes.Buffer, text string) {
	for _, line := range wrap(text, 76) {
		fmt.Fprintf(w, "// %s\n", line)
	}
}

func writeNames(w *bytes.Buffer, g group, names []string) {
	writeComment(w, fmt.Sprintf("%s lists %s in byte order. Each widths array for these fonts is indexed in the same order.", g.names, g.comment))
	fmt.Fprintf(w, "var %s = [...]string{\n", g.names)
	for _, name := range names {
		fmt.Fprintf(w, "\t%q,\n", name)
	}
	w.WriteString("}\n\n")
}

func writeWidths(w *bytes.Buffer, t table, names []string, widths map[string]int) {
	fonts := t.font
	if t.sameAs != "" {
		fonts += " and " + t.sameAs
	}
	writeComment(w, fmt.Sprintf("%s holds the advance widths of %s, in thousandths of the font size.", t.variable, fonts))
	fmt.Fprintf(w, "var %s = [...]uint16{", t.variable)
	for i, name := range names {
		if i%12 == 0 {
			w.WriteString("\n\t")
		}
		fmt.Fprintf(w, "%d, ", widths[name])
	}
	w.WriteString("\n}\n\n")
}

// wrap breaks text into lines of at most width bytes at spaces.
func wrap(text string, width int) []string {
	var lines []string
	line := ""
	for word := range strings.FieldsSeq(text) {
		if line != "" && len(line)+1+len(word) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}

	return append(lines, line)
}
