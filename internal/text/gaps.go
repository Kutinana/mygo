package text

import "slices"

// boundaryGaps supplies advances at logical rune boundaries. Only boundaries
// strictly inside a line take space. ShapeWithGaps supplies the wrapping and
// placement functions so ordinary text needn't link the extra shaping.
type boundaryGaps struct {
	offsets []int
	width   float32
	origin  int // absolute rune offset of the text being wrapped
	wrap    func(engine, []rune, Style, []Span, bool, bool, *hyphens, boundaryGaps) gapWrap
	place   func(boundaryGaps, *Line)
}

type gapWrap struct {
	shape func(pos int, limit float32) []shapedLine
	fit   func(shapedLine, float32) shapedLine
}

func (g boundaryGaps) within(start, end int) []int {
	if end <= start+1 || len(g.offsets) == 0 {
		return nil
	}
	first, _ := slices.BinarySearch(g.offsets, start+1)
	last, _ := slices.BinarySearch(g.offsets, end)
	return g.offsets[first:last]
}

func wrapGaps(e engine, text []rune, style Style, spans []Span, rtl, wholeWords bool, hy *hyphens, gaps boundaryGaps) gapWrap {
	var reference []shapedLine
	return gapWrap{
		shape: func(pos int, limit float32) []shapedLine {
			end := len(text)
			// Once gaps shift a break, reshape around it using the original
			// breaks as window boundaries. Keep a following line for context
			// and leave that last line of the window for the next pass.
			for len(reference) > 0 && reference[0].end <= pos {
				reference = reference[1:]
			}
			if len(reference) > 2 {
				end = reference[1].end
			}
			lines := e.shape(text[pos:end], style, spansIn(spans, pos, end), limit, rtl, wholeWords)
			if end < len(text) && len(lines) < 2 {
				end = len(text)
				lines = e.shape(text[pos:], style, spansIn(spans, pos, end), limit, rtl, wholeWords)
			}
			offsetLines(lines, pos)
			if end < len(text) {
				return lines[:len(lines)-1]
			}
			reference = lines
			return lines
		},
		fit: func(l shapedLine, limit float32) shapedLine {
			if len(gaps.within(gaps.origin+l.start, gaps.origin+l.end)) == 0 {
				return l
			}
			return fitGapLine(e, l, text, style, spans, limit, rtl, wholeWords, hy, gaps)
		},
	}
}

// fitGapLine keeps the native break opportunities. The native engine sees
// only glyph advances, so retry at narrower widths when the gaps overflow.
// Search for the latest fitting break: moving one glyph to the next line
// can also remove the gap in front of it.
func fitGapLine(e engine, l shapedLine, text []rune, style Style, spans []Span, limit float32, rtl, wholeWords bool, hy *hyphens, gaps boundaryGaps) shapedLine {
	measure := func(line shapedLine) (float32, float32) {
		w, pad := paddedWidth(line, text, spans)
		if c := softBreak(line, text); c >= 0 && hy != nil {
			pad += hy.lineWidth(line, text, c) - w
		}
		n := len(gaps.within(gaps.origin+line.start, gaps.origin+line.end))
		return w, pad + float32(n)*gaps.width
	}
	w, extra := measure(l)
	if w+extra <= limit+1e-3 {
		return l
	}
	part := text[l.start:l.end]
	partSpans := spansIn(spans, l.start, l.end)
	lo, hi := min(float32(1), limit), limit
	trial := min(hi, max(lo, limit-extra))
	onlyGaps := hy == nil && !padded(spans)
	shortest := l
	var best shapedLine
	for {
		lines := e.shape(part, style, partSpans, trial, rtl, wholeWords)
		if len(lines) == 0 || lines[0].end == 0 {
			break
		}
		offsetLines(lines[:1], l.start)
		candidate := lines[0]
		if candidate.end < shortest.end {
			shortest = candidate
		}
		w, extra := measure(candidate)
		if w+extra <= limit+1e-3 {
			best, lo = candidate, trial
			// With no span padding or discretionary hyphen, any later
			// break includes at least the gaps already in this line.
			if onlyGaps {
				at := limit - extra
				if at <= trial+1e-3 || best.end == l.end {
					return best
				}
				if at < hi {
					hi, trial = at, at
					continue
				}
			}
		} else {
			hi = trial
		}
		if hi-lo <= 1e-3 {
			break
		}
		trial = (lo + hi) / 2
	}
	if best.end > 0 {
		return best
	}
	return shortest // A single cluster or unbreakable word can overflow.
}

type lineGap struct {
	index int
	x, w  float32 // Relative to the aligned line's X.
	rtl   bool
}

// place leaves glyph advances and source clusters intact. The visual leading
// edge of the following cluster is shifted away from the boundary.
func placeGaps(g boundaryGaps, line *Line) {
	offsets := g.within(line.Start, line.End)
	if len(offsets) == 0 {
		return
	}
	var dx float32
	for i := 0; i < len(line.Glyphs); {
		first := line.Glyphs[i]
		j := i + 1
		left, right := first.X, first.X+first.Advance
		for j < len(line.Glyphs) && line.Glyphs[j].Cluster == first.Cluster && line.Glyphs[j].Runes == first.Runes {
			a := line.Glyphs[j]
			left, right = min(left, a.X), max(right, a.X+a.Advance)
			j++
		}
		_, found := slices.BinarySearch(offsets, first.Cluster)
		add := found && first.Runes > 0
		if add && !first.RTL {
			line.gaps = append(line.gaps, lineGap{first.Cluster, left + dx, g.width, false})
			dx += g.width
		}
		for k := i; k < j; k++ {
			line.Glyphs[k].X += dx
		}
		if add && first.RTL {
			line.gaps = append(line.gaps, lineGap{first.Cluster, right + dx, g.width, true})
			dx += g.width
		}
		i = j
	}
	line.Width += dx
	line.padding += dx
}

func (g lineGap) mid(line *Line) float32 { return line.X + g.x + g.w/2 }
