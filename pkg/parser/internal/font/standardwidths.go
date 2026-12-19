package font

import "slices"

// standardFontWidth returns the advance width of a glyph in one of the 14
// standard fonts, by Adobe glyph name, in thousandths of the font size. ok is
// false when the font's published metrics do not list the glyph.
//
// A PDF can use a standard font without a Widths array and without an embedded
// font program, because a reader is expected to know these metrics. Without
// them every glyph has zero width, and a line of text collapses onto one
// point.
func standardFontWidth(font standardFont, glyph string) (width int, ok bool) {
	names, widths := standardFontMetrics(font)
	i, found := slices.BinarySearch(names, glyph)
	if !found {
		return 0, false
	}

	return int(widths[i]), true
}

// standardFontMetrics returns the glyph names of a standard font in byte
// order and the advance width of each. The oblique faces of Helvetica have the
// widths of the upright faces. The Courier fonts have no table: loadType1
// gives all of their glyphs the width 600.
func standardFontMetrics(font standardFont) (names []string, widths []uint16) {
	switch font {
	case stdHelvetica, stdHelveticaOblique:
		return standardLatinGlyphNames[:], standardHelveticaWidths[:]
	case stdHelveticaBold, stdHelveticaBoldOblique:
		return standardLatinGlyphNames[:], standardHelveticaBoldWidths[:]
	case stdTimes:
		return standardLatinGlyphNames[:], standardTimesRomanWidths[:]
	case stdTimesBold:
		return standardLatinGlyphNames[:], standardTimesBoldWidths[:]
	case stdTimesOblique:
		return standardLatinGlyphNames[:], standardTimesItalicWidths[:]
	case stdTimesBoldOblique:
		return standardLatinGlyphNames[:], standardTimesBoldItalicWidths[:]
	case stdSymbol:
		return standardSymbolGlyphNames[:], standardSymbolWidths[:]
	case stdDingbats:
		return standardDingbatsGlyphNames[:], standardDingbatsWidths[:]
	default:
		return nil, nil
	}
}
