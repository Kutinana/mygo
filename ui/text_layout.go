package ui

import (
	"math"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/egoist/mygo/internal/text"
)

// TextLayout is retained shaped text for a custom text control. It owns font
// and geometry results, not editable document state. Cache layouts of the
// paragraphs or lines you display, and replace only those affected by an edit.
// Its geometry methods are safe from any goroutine. Drawing uses a Painter
// during the view's frame. Offsets are UTF-16, matching TextInputClient.
type TextLayout struct {
	mu         sync.Mutex
	l          *text.Layout
	units      []int // rune offset -> UTF-16 offset
	boundaries []int // grapheme boundaries in runes
	spans      []Span
}

// TextAffinity chooses a caret's preceding or following logical edge. Bidi
// boundaries and soft wraps can give the same index two visual positions.
type TextAffinity = text.Affinity

const (
	TextDownstream = text.Downstream
	TextUpstream   = text.Upstream
)

// TextCaretPosition retains a UTF-16 index and its visual affinity.
type TextCaretPosition struct {
	Index    int
	Affinity TextAffinity
}

func (t *TextLayout) position(p TextCaretPosition) text.CaretPosition {
	return text.CaretPosition{Index: t.runeAt(p.Index, false), Affinity: p.Affinity}
}

// CaretAt returns the rectangle of the requested visual edge.
func (t *TextLayout) CaretAt(p TextCaretPosition) Rect {
	t.mu.Lock()
	defer t.mu.Unlock()
	x, y, h := t.l.CaretAt(t.position(p))
	return Rect{x, y, 1, h}
}

// PositionAt retains affinity while hit-testing whole graphemes.
func (t *TextLayout) PositionAt(point Point) TextCaretPosition {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.l.PositionAt(point.X, point.Y)
	return TextCaretPosition{Index: t.units[p.Index], Affinity: p.Affinity}
}

// MoveCaret moves one visual grapheme left (negative) or right (positive).
func (t *TextLayout) MoveCaret(p TextCaretPosition, direction int) TextCaretPosition {
	t.mu.Lock()
	defer t.mu.Unlock()
	next := t.l.MoveCaret(t.position(p), direction)
	return TextCaretPosition{Index: t.units[next.Index], Affinity: next.Affinity}
}

// SelectionRanges maps a visual gesture to logical UTF-16 ranges, preserving
// discontiguous selections through mixed-direction text. Supply these ranges
// to SelectionRects and to your buffer's copy/replacement operations.
func (t *TextLayout) SelectionRanges(anchor, caret TextCaretPosition) []TextInputRange {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []TextInputRange
	for _, r := range t.l.SelectionRanges(t.position(anchor), t.position(caret)) {
		out = append(out, TextInputRange{Start: t.units[r.Start], End: t.units[r.End]})
	}
	return out
}

// ShapeText shapes text with the system's fonts, fallback, bidi and line
// breaking, wrapping at width DIPs (zero only breaks at newlines). It does not
// retain a copy of an editor document or install keyboard/editing behavior.
func ShapeText(s string, font Font, width float32) *TextLayout { return shapeText(s, font, width, nil) }

// ShapeRichText shapes the existing display-only Span styles into retained
// geometry, so an application-owned rich editor can render its own runs.
func ShapeRichText(spans []Span, font Font, width float32) *TextLayout {
	return ShapeRichTextWith(spans, font, TextShape{Width: width})
}

// TextShape is how ShapeRichTextWith lays text out.
type TextShape struct {
	// Width wraps lines at it, in DIPs; zero only breaks at newlines.
	Width float32
	// Align aligns the lines within Width: Start (the default, the right
	// in right-to-left paragraphs, and of a right-to-left Direction),
	// Center or End.
	Align Align
	// Direction is that of the element the text shows in
	// (Context.Direction): right to left, lines start at the right, as
	// those of Text, and paragraphs without a strongly directional
	// character, as an empty one, read right to left. The others read in
	// the direction of their first strong character either way.
	Direction Direction
	// Justify stretches every line Width wraps to Width, but the last of
	// each paragraph, by widening the spaces between its words and the
	// room after Han characters and kana, as printed prose sets them.
	// Align places the last lines, and those with nothing to widen, as a
	// word broken across lines. The whitespace ending a line hangs past
	// Width.
	Justify bool
	// Indent moves the first line of the text this many DIPs in from the
	// side its paragraph starts at, the left or the right, and wraps it
	// that much narrower, as CSS's text-indent: a book indents its
	// paragraphs so. The lines after a newline are not indented.
	Indent float32
	// NoBreakWords breaks lines only between words: a word wider than
	// Width overflows it instead of breaking.
	NoBreakWords bool
	// Balance wraps each paragraph in lines of about the same length, at
	// the narrowest width that keeps them as many as Width wraps, as
	// Text's Balance does.
	Balance bool
	// Pretty keeps the last line of each paragraph from holding a single
	// word, as Text's Pretty does.
	Pretty bool
}

// ShapeRichTextWith shapes spans as ShapeRichText does, laid out as shape
// says: a rich text editor aligns its paragraphs.
func ShapeRichTextWith(spans []Span, font Font, shape TextShape) *TextLayout {
	return shapeRichText(spans, font, shape, nil)
}

// ShapeRichTextWithGaps shapes spans with extra advance at ordered UTF-16
// boundaries. A gap takes space only when both sides are on the same line.
func ShapeRichTextWithGaps(spans []Span, font Font, width float32, align Align, offsets []int, gapWidth float32) *TextLayout {
	shape := TextShape{Width: width, Align: align}
	if gapWidth <= 0 || len(offsets) == 0 {
		return ShapeRichTextWith(spans, font, shape)
	}
	return shapeRichText(spans, font, shape, func(params text.Params) *text.Layout {
		runeOffsets := make([]int, 0, len(offsets))
		i, units := 0, 0
		for _, r := range params.Text {
			for len(offsets) > 0 && offsets[0] < units {
				offsets = offsets[1:]
			}
			if len(offsets) == 0 {
				break
			}
			if offsets[0] == units && i > 0 {
				runeOffsets = append(runeOffsets, i)
			}
			i++
			units += utf16.RuneLen(r)
		}
		return text.Shared().ShapeWithGaps(params, runeOffsets, gapWidth)
	})
}

func shapeRichText(spans []Span, font Font, shape TextShape, layout func(text.Params) *text.Layout) *TextLayout {
	var b strings.Builder
	for _, sp := range spans {
		b.WriteString(sp.Text)
	}
	return shapeTextAligned(b.String(), font, shape, slices.Clone(spans), layout)
}

func shapeText(s string, font Font, width float32, spans []Span) *TextLayout {
	return shapeTextAligned(s, font, TextShape{Width: width}, spans, nil)
}

func shapeTextAligned(s string, font Font, shape TextShape, spans []Span, layout func(text.Params) *text.Layout) *TextLayout {
	params := text.Params{Text: s, Style: font.style(), Width: shape.Width, KeepSpaces: true, Spans: encodeSpans(spans), RTL: shape.Direction == RightToLeft,
		Justify: shape.Justify, Indent: shape.Indent, NoBreakWords: shape.NoBreakWords, Balance: shape.Balance, Pretty: shape.Pretty}
	if shape.Justify {
		text.Shared().UseJustify()
	}
	if shape.Pretty {
		text.Shared().UsePretty()
	}
	switch {
	case shape.Align == Center:
		params.Align = text.Center
	case shape.Direction == RightToLeft && shape.Align == End:
		params.Align = text.Left
	case shape.Direction == RightToLeft:
		params.Align = text.Right
	case shape.Align == End:
		params.Align = text.End
	}
	var l *text.Layout
	if layout != nil {
		l = layout(params)
	} else {
		l = text.Shared().Shape(params)
	}
	t := &TextLayout{l: l, units: make([]int, len(l.Runes)+1), spans: spans}
	for i, r := range l.Runes {
		t.units[i+1] = t.units[i] + utf16.RuneLen(r)
	}
	var boundaries text.Boundaries
	boundaries.Reset(l.Runes)
	// Boundary iteration is per shaped paragraph, never per document edit.
	t.boundaries = boundaries.GraphemeOffsets()
	return t
}

// TextObject is an inline object of a TextLayout (Span.ObjectWidth): the
// UTF-16 offset of its object replacement character, and its box,
// standing on its line's baseline, ObjectDescent of it below, or as far
// off it as its span's BaselineShift.
type TextObject struct {
	Index int
	Rect  Rect
}

// Objects returns the inline objects of the layout, in the order of the
// text, where a rich text editor draws its attachments.
func (t *TextLayout) Objects() []TextObject {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []TextObject
	var spans []text.Span
	for _, line := range t.l.Lines {
		for _, g := range line.Glyphs {
			if !g.Object {
				continue
			}
			if spans == nil {
				spans = text.DecodeSpans(t.l.Params.Spans)
			}
			h, d := objectMetrics(spans, g.Cluster)
			out = append(out, TextObject{Index: t.units[g.Cluster], Rect: Rect{X: g.X, Y: line.Baseline - h, W: g.Advance, H: h + d}})
		}
	}
	return out
}

// objectMetrics returns how far above the line's baseline the inline
// object at rune i of a text of spans reaches, and how far below it: its
// height and descent, shifted with its span (Span.BaselineShift).
func objectMetrics(spans []text.Span, i int) (h, d float32) {
	for _, sp := range spans {
		if i < sp.End {
			return sp.ObjectHeight + sp.BaselineShift, sp.ObjectDescent - sp.BaselineShift
		}
	}
	return 0, 0
}

// TextLine is a line of a TextLayout, in DIPs from the layout's top-left
// corner and in UTF-16 offsets, as its other methods take them.
type TextLine struct {
	// Rect is the line's box: X includes the alignment and the indent,
	// and W the whitespace ending the line, which the layout keeps.
	Rect Rect
	// Baseline is the y of the line's baseline; Ascent and Descent how
	// far its fonts and objects reach above and below it.
	Baseline, Ascent, Descent float32
	// Start and End are the offsets of the text the line holds: a newline
	// ending it is not included, and End is the next line's Start when the
	// line wraps.
	Start, End int
	// RTL reports a line of a paragraph reading right to left.
	RTL bool
}

// Lines returns the lines of the layout, from the top: where a page
// ends, which line holds an offset, or how many lines fit a height.
func (t *TextLayout) Lines() []TextLine {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]TextLine, len(t.l.Lines))
	for i, line := range t.l.Lines {
		out[i] = TextLine{
			Rect:     Rect{line.X, line.Y, line.Width, line.Height},
			Baseline: line.Baseline, Ascent: line.Ascent, Descent: line.Descent,
			Start: t.units[line.Start], End: t.units[line.End],
			RTL: line.RTL,
		}
	}
	return out
}

// Size is the layout's extent in DIPs.
func (t *TextLayout) Size() (float32, float32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.l.Width, t.l.Height
}

func (t *TextLayout) runeAt(index int, forward bool) int {
	i, found := slices.BinarySearch(t.units, max(0, min(index, t.units[len(t.units)-1])))
	if !found && !forward {
		i--
	}
	b, found := slices.BinarySearch(t.boundaries, i)
	if !found {
		if forward {
			i = t.boundaries[b]
		} else {
			i = t.boundaries[b-1]
		}
	}
	return i
}

// Caret gives the caret rectangle at index, snapped to a whole grapheme.
func (t *TextLayout) Caret(index int) Rect {
	t.mu.Lock()
	defer t.mu.Unlock()
	x, y, h := t.l.Caret(t.runeAt(index, false))
	return Rect{x, y, 1, h}
}

// PreviousBoundary and NextBoundary find neighboring whole-grapheme offsets
// for logical deletion and navigation. Visual selection policy remains with
// the application, which can keep multiple ranges and caret affinity.
func (t *TextLayout) PreviousBoundary(index int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := t.runeAt(index, false)
	b, _ := slices.BinarySearch(t.boundaries, i)
	return t.units[t.boundaries[max(0, b-1)]]
}
func (t *TextLayout) NextBoundary(index int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := t.runeAt(index, false)
	b, _ := slices.BinarySearch(t.boundaries, i)
	return t.units[t.boundaries[min(len(t.boundaries)-1, b+1)]]
}

// IndexAt finds the nearest whole-grapheme caret in visual layout order.
func (t *TextLayout) IndexAt(point Point) int { return t.PositionAt(point).Index }

// SelectionRects returns the visual rectangles of one or more logical
// ranges, preserving gaps in bidi selections. An editor supplies its own
// range set and selection policy; the layout does not reduce it to one range.
func (t *TextLayout) SelectionRects(ranges ...TextInputRange) []Rect {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Rect
	for _, r := range ranges {
		r = platformTextRange(r)
		for _, b := range t.l.SelectionVisual(t.runeAt(r.Start, false), t.runeAt(r.End, true), false) {
			out = append(out, Rect{b.X, b.Y, b.W, b.H})
		}
	}
	return out
}

// InkBounds returns the DIPs occupied by glyph ink in a UTF-16 range,
// relative to the layout's top-left corner. It measures the glyphs with
// coverage rather than advance boxes. A range without ink returns false.
func (t *TextLayout) InkBounds(r TextInputRange) (Rect, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r = platformTextRange(r)
	start, end := t.runeAt(r.Start, false), t.runeAt(r.End, true)
	if r.Start == r.End || start >= end {
		return Rect{}, false
	}

	sys := text.Shared()
	const scale = 2
	var bounds Rect
	for _, line := range t.l.Lines {
		if line.End <= start || line.Start >= end {
			continue
		}
		for _, glyph := range line.Glyphs {
			if glyph.Object || glyph.ID == 0 || glyph.Runes == 0 ||
				glyph.Cluster >= end || glyph.Cluster+glyph.Runes <= start {
				continue
			}
			pen := glyph.X * scale
			origin := float32(math.Floor(float64(pen)))
			left, top, w, h, pix := sys.GlyphBitmap(glyph.Font, glyph.ID, scale, pen-origin, 0)
			minX, minY, maxX, maxY := w, h, -1, -1
			for i, coverage := range pix {
				if coverage != 0 {
					x, y := i%w, i/w
					minX, minY, maxX, maxY = min(minX, x), min(minY, y), max(maxX, x), max(maxY, y)
				}
			}
			if maxX < minX {
				continue
			}
			x, y := (origin+float32(left+minX))/scale, glyph.Y+float32(top+minY)/scale
			right, bottom := (origin+float32(left+maxX+1))/scale, glyph.Y+float32(top+maxY+1)/scale
			if bounds.W > 0 {
				x, y, right, bottom = min(x, bounds.X), min(y, bounds.Y), max(right, bounds.X+bounds.W), max(bottom, bounds.Y+bounds.H)
			}
			bounds = Rect{X: x, Y: y, W: right - x, H: bottom - y}
		}
	}
	return bounds, bounds.W > 0
}

func platformTextRange(r TextInputRange) TextInputRange {
	if r.Start > r.End {
		r.Start, r.End = r.End, r.Start
	}
	return r
}

// TextLayout paints a retained layout at (x,y) in DIPs, with color as the
// default foreground. Span colors and decorations paint as RichText does.
func (p *Painter) TextLayout(layout *TextLayout, x, y float32, color Color) {
	if layout == nil {
		return
	}
	layout.mu.Lock()
	defer layout.mu.Unlock()
	p.textLayout(layout.l, x, y, color, textStyle{size: layout.l.Params.Style.FontSize()}, newSpanPaint(layout.spans))
}
