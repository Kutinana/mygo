package editor

import (
	"slices"
	"strings"
	"unsafe"

	"github.com/egoist/mygo/internal/rope"
)

// Bracket matching, outside strings and comments by the tokens of the
// lines, within a bounded scan as Zed bounds its queries.

const (
	bracketScanLines     = 1000
	bracketScanBytes     = 64 << 10
	maxBracketLineCache  = 2048
	maxBracketCacheBytes = 256 << 10
	maxBracketLineBytes  = maxTokenize
	maxBracketsPerLine   = 256
	bracketSummaryBase   = 64
	lineBracketSize      = int(unsafe.Sizeof(lineBracket{}))
)

// lineBracket is a single-byte code-token bracket on a line.
type lineBracket struct {
	col int32
	ch  byte
}

// lineBracketSummary caches the code-token brackets of a line along with
// the highlighter start state they were computed from.
type lineBracketSummary struct {
	state    uint64
	brackets []lineBracket
	used     uint64
}

func summaryBytes(bs []lineBracket) int {
	return bracketSummaryBase + cap(bs)*lineBracketSize
}

// bracketLineCache keeps compact per-line bracket summaries across edits,
// bounded by both maxBracketLineCache entries and maxBracketCacheBytes bytes.
type bracketLineCache struct {
	m      map[int]lineBracketSummary
	opens  string
	closes string
	stamp  uint64
	bytes  int
}

func (c *bracketLineCache) reset() {
	c.m = nil
	c.opens = ""
	c.closes = ""
	c.stamp = 0
	c.bytes = 0
}

func (c *bracketLineCache) delete(line int) {
	if e, ok := c.m[line]; ok {
		c.bytes -= summaryBytes(e.brackets)
		delete(c.m, line)
	}
}

func (c *bracketLineCache) put(line int, state uint64, bs []lineBracket) {
	add := summaryBytes(bs)
	if add > maxBracketCacheBytes {
		return
	}
	if c.m == nil {
		c.m = make(map[int]lineBracketSummary)
	}
	c.stamp++
	if old, exists := c.m[line]; exists {
		c.bytes -= summaryBytes(old.brackets)
		delete(c.m, line)
	}
	c.evictFor(add)
	c.m[line] = lineBracketSummary{state: state, brackets: bs, used: c.stamp}
	c.bytes += add
}

func (c *bracketLineCache) evictFor(add int) {
	if len(c.m) < maxBracketLineCache && c.bytes+add <= maxBracketCacheBytes {
		return
	}
	const halfEntries = maxBracketLineCache / 2
	const halfBytes = maxBracketCacheBytes / 2
	if c.stamp > halfEntries {
		cutoff := c.stamp - halfEntries
		for k, e := range c.m {
			if e.used <= cutoff {
				c.bytes -= summaryBytes(e.brackets)
				delete(c.m, k)
			}
		}
	}
	if len(c.m) >= maxBracketLineCache || c.bytes+add > maxBracketCacheBytes {
		for k, e := range c.m {
			c.bytes -= summaryBytes(e.brackets)
			delete(c.m, k)
			if len(c.m) <= halfEntries && c.bytes+add <= halfBytes {
				break
			}
		}
	}
}

// bracketCache keeps the brackets around the newest caret, found once
// for a version and a caret.
type bracketCache struct {
	version     uint64
	hlGen       int
	at          int
	open, close Range
	ok          bool
	valid       bool
}

// bracketPairs returns the language's brackets of one byte each.
func (ed *editor) bracketPairs() (opens, closes string) {
	l := ed.language()
	if l == nil {
		return "([{", ")]}"
	}
	for _, p := range l.Brackets {
		if len(p.Open) == 1 && len(p.Close) == 1 && p.Open != "<" {
			opens += p.Open
			closes += p.Close
		}
	}
	return opens, closes
}

func bracketToken(k TokenKind) bool {
	return k != TokenString && k != TokenComment && k != TokenRegexp && k != TokenEscape && k != TokenCode
}

// matchBracket finds the bracket matching the one at off.
func (ed *editor) matchBracket(off int) (int, int, bool) {
	r := &ed.view.text
	opens, closes := ed.bracketPairs()
	c := r.ByteAt(off)
	for i := 0; i < len(opens); i++ {
		if opens[i] == c {
			if z, ok := ed.scanBracket(off+1, 1, opens[i], closes[i], opens, closes); ok {
				return off, z, true
			}
			return 0, 0, false
		}
		if closes[i] == c {
			if a, ok := ed.scanBracket(off-1, -1, closes[i], opens[i], opens, closes); ok {
				return a, off, true
			}
			return 0, 0, false
		}
	}
	return 0, 0, false
}

// scanBracket looks from off in dir for the unmatched want, counting
// nested pairs of same and want, skipping strings and comments.
func (ed *editor) scanBracket(off, dir int, same, want byte, opens, closes string) (int, bool) {
	r := &ed.view.text
	if off < 0 || off >= r.Len() {
		return 0, false
	}
	line := r.LineOf(off)
	startCol := off - r.LineStart(line)
	depth := 0
	if dir > 0 {
		end := min(r.LineCount(), line+bracketScanLines, r.LineOf(off+bracketScanBytes)+1)
		for i := line; i < end; i++ {
			if bs, ok := ed.view.lineBrackets(i, opens, closes); ok {
				for _, b := range bs {
					if i == line && int(b.col) < startCol {
						continue
					}
					if b.ch == same {
						depth++
					} else if b.ch == want {
						if depth == 0 {
							return r.LineStart(i) + int(b.col), true
						}
						depth--
					}
				}
				continue
			}
			fromCol := 0
			if i == line {
				fromCol = startCol
			}
			if pos, found := ed.scanBracketLineForward(i, fromCol, same, want, &depth); found {
				return pos, true
			}
		}
	} else {
		end := max(0, line-bracketScanLines, r.LineOf(off-bracketScanBytes))
		for i := line; i >= end; i-- {
			if bs, ok := ed.view.lineBrackets(i, opens, closes); ok {
				for j := len(bs) - 1; j >= 0; j-- {
					b := bs[j]
					if i == line && int(b.col) > startCol {
						continue
					}
					if b.ch == same {
						depth++
					} else if b.ch == want {
						if depth == 0 {
							return r.LineStart(i) + int(b.col), true
						}
						depth--
					}
				}
				continue
			}
			maxCol := -1
			if i == line {
				maxCol = startCol
			}
			if pos, found := ed.scanBracketLineBackward(i, maxCol, same, want, &depth); found {
				return pos, true
			}
		}
	}
	return 0, false
}

// lineBrackets returns the cached code-token brackets of line i, computing
// and caching them on a miss or highlighter state change. Oversized lines
// (> maxBracketLineBytes) and dense lines (> maxBracketsPerLine brackets)
// return (nil, false) without allocating or caching a summary so callers
// fall back to on-demand scanning.
func (v *view) lineBrackets(i int, opens, closes string) ([]lineBracket, bool) {
	c := &v.bracketLines
	if c.opens != opens || c.closes != closes {
		c.reset()
		c.opens, c.closes = opens, closes
	}
	var state uint64
	if th, ok := v.hl.(*tokenHighlighter); ok {
		state, _ = th.stateOf(i)
	}
	if e, ok := c.m[i]; ok && e.state == state {
		if c.stamp-e.used > maxBracketLineCache/4 {
			e.used = c.stamp
			c.m[i] = e
		}
		return e.brackets, true
	}
	var s string
	if l, ok := v.lines.m[i]; ok {
		if len(l.text) > maxBracketLineBytes {
			c.delete(i)
			return nil, false
		}
		s = l.text
	} else {
		start, end := v.text.LineRange(i)
		if end-start > maxBracketLineBytes {
			c.delete(i)
			return nil, false
		}
		s = v.text.Slice(start, end)
	}
	var bs []lineBracket
	cacheable := true
	if hasAnyByte(s, opens, closes) {
		var toks []Token
		toks, cacheable = v.lineTokensCacheable(i, s)
		var buf [maxBracketsPerLine]lineBracket
		out := buf[:0]
		ti := 0
		for k := 0; k < len(s); k++ {
			ch := s[k]
			if indexByte(opens, ch) < 0 && indexByte(closes, ch) < 0 {
				continue
			}
			for ti < len(toks) && toks[ti].End <= k {
				ti++
			}
			if ti < len(toks) && !bracketToken(toks[ti].Kind) {
				continue
			}
			if len(out) == len(buf) {
				c.delete(i)
				return nil, false
			}
			out = append(out, lineBracket{col: int32(k), ch: ch})
		}
		if len(out) > 0 {
			bs = slices.Clone(out)
		}
	}
	if cacheable {
		c.put(i, state, bs)
	}
	return bs, true
}

// lineTokens returns the tokens of line i, whose text is s, without
// laying it out: those of the line laid out when it is, else in a
// buffer the next call reuses. Nil means the whole line is code, as a
// line starting outside strings and comments without the characters
// that start them is, without tokenizing it.
func (v *view) lineTokens(i int, s string) []Token {
	toks, _ := v.lineTokensCacheable(i, s)
	return toks
}

func (v *view) lineTokensCacheable(i int, s string) ([]Token, bool) {
	if l, ok := v.lines.m[i]; ok && l.exact {
		return l.toks, true
	}
	if v.hl == nil || len(s) > maxTokenize {
		return nil, true
	}
	// The default highlighter's lines starting in code without the
	// characters starting strings and comments are all code.
	if th, ok := v.hl.(*tokenHighlighter); ok {
		if state, _ := th.stateOf(i); state == 0 && !strings.ContainsAny(s, "\"'`/#*-<%;") {
			return nil, true
		}
		v.tokScratch, _ = v.hl.Tokens(i, s, v.tokScratch[:0])
		return v.tokScratch, true
	}
	var final bool
	v.tokScratch, final = v.hl.Tokens(i, s, v.tokScratch[:0])
	return v.tokScratch, final
}

// enclosingBrackets returns the innermost pair of brackets around off,
// the ranges of the opening and the closing one, as Zed highlights.
func (ed *editor) enclosingBrackets(off int) (Range, Range, bool) {
	c := &ed.brackets
	if c.valid && c.version == ed.view.version && c.hlGen == ed.view.hlGen && c.at == off {
		return c.open, c.close, c.ok
	}
	open, close, ok := ed.bracketsAround(off, off)
	*c = bracketCache{version: ed.view.version, hlGen: ed.view.hlGen, at: off, open: open, close: close, ok: ok, valid: true}
	return open, close, ok
}

// bracketsAround returns the innermost pair of brackets around a to z,
// or touching them, as BracketMatcher says: the highlighter's, when it
// matches brackets, else those the tokens show outside strings and
// comments.
func (ed *editor) bracketsAround(a, z int) (Range, Range, bool) {
	if bm, ok := ed.highlighter().(BracketMatcher); ok {
		return bm.EnclosingBrackets(a, z)
	}
	o, c, ok := ed.enclosingBracketsOf(a, z)
	return Range{o, o + 1}, Range{c, c + 1}, ok
}

// highlighter returns the buffer's highlighter, up to date, or nil.
func (ed *editor) highlighter() Highlighter {
	if b := ed.buf(); b != nil {
		return b.highlighter()
	}
	return nil
}

// enclosingBracketsOf returns the innermost pair of brackets around a to
// z, by the tokens: the pair a bracket just before z closes, or one at a
// opens, when it holds them, else the opening bracket before a and the
// closing one at or after z.
func (ed *editor) enclosingBracketsOf(a, z int) (int, int, bool) {
	r := &ed.view.text
	opens, closes := ed.bracketPairs()
	o, c, ok := 0, 0, false
	if z > 0 && indexByte(closes, r.ByteAt(z-1)) >= 0 && bracketToken(ed.tokenAt(z)) {
		if o2, c2, ok2 := ed.matchBracket(z - 1); ok2 && o2 <= a {
			o, c, ok = o2, c2, true
		}
	}
	if a < r.Len() && indexByte(opens, r.ByteAt(a)) >= 0 && bracketToken(ed.tokenAt(a+1)) {
		if o2, c2, ok2 := ed.matchBracket(a); ok2 && c2 >= z-1 && (!ok || c2-o2 < c-o) {
			o, c, ok = o2, c2, true
		}
	}
	if ok {
		return o, c, true
	}
	from := a - 1
	for tries := 0; tries < 64 && from >= 0; tries++ {
		open, which, ok := ed.unmatchedOpener(from, opens, closes)
		if !ok {
			return 0, 0, false
		}
		close, ok := ed.scanBracket(open+1, 1, opens[which], closes[which], opens, closes)
		if ok && close >= z {
			return open, close, true
		}
		from = open - 1
	}
	return 0, 0, false
}

// unmatchedOpener scans back from off for an opening bracket the closing
// ones after it do not close, in one pass for every kind of bracket.
func (ed *editor) unmatchedOpener(off int, opens, closes string) (int, int, bool) {
	r := &ed.view.text
	if off < 0 || (len(opens) == 0 && len(closes) == 0) {
		return 0, 0, false
	}
	var stackBuf [32]byte
	stack := stackBuf[:0]
	line := r.LineOf(min(off, r.Len()))
	startCol := off - r.LineStart(line)
	end := max(0, line-bracketScanLines, r.LineOf(off-bracketScanBytes))
	for i := line; i >= end; i-- {
		if bs, ok := ed.view.lineBrackets(i, opens, closes); ok {
			for j := len(bs) - 1; j >= 0; j-- {
				b := bs[j]
				if i == line && int(b.col) > startCol {
					continue
				}
				if indexByte(closes, b.ch) >= 0 {
					stack = append(stack, b.ch)
					continue
				}
				oj := indexByte(opens, b.ch)
				if oj < 0 {
					continue
				}
				if n := len(stack); n > 0 {
					if stack[n-1] == closes[oj] {
						stack = stack[:n-1]
					}
					continue
				}
				return r.LineStart(i) + int(b.col), oj, true
			}
			continue
		}
		maxCol := -1
		if i == line {
			maxCol = startCol
		}
		if pos, oj, found := ed.unmatchedOpenerLine(i, maxCol, opens, closes, &stack); found {
			return pos, oj, true
		}
	}
	return 0, 0, false
}

// scanBracketLineForward scans line i on demand from fromCol to end of line
// without allocating a per-line bracket summary.
func (ed *editor) scanBracketLineForward(i, fromCol int, same, want byte, depth *int) (int, bool) {
	r := &ed.view.text
	var s string
	var lineStart int
	if l, ok := ed.view.lines.m[i]; ok {
		s = l.text
		if fromCol >= len(s) {
			return 0, false
		}
		lineStart = -1
	} else {
		start, end := r.LineRange(i)
		lineLen := end - start
		if fromCol >= lineLen {
			return 0, false
		}
		if lineLen > maxTokenize {
			found := -1
			pos := start + fromCol
			r.Chunks(pos, end, func(chunk string) bool {
				for k := 0; k < len(chunk); k++ {
					c := chunk[k]
					if c == same {
						*depth++
					} else if c == want {
						if *depth == 0 {
							found = pos + k
							return false
						}
						*depth--
					}
				}
				pos += len(chunk)
				return true
			})
			return found, found >= 0
		}
		s = r.Slice(start, end)
		lineStart = start
	}
	toks := ed.view.lineTokens(i, s)
	ti := tokenIndexAt(toks, fromCol)
	for at := fromCol; at < len(s); at++ {
		c := s[at]
		if c != same && c != want {
			continue
		}
		for ti < len(toks) && toks[ti].End <= at {
			ti++
		}
		if ti < len(toks) && !bracketToken(toks[ti].Kind) {
			continue
		}
		if c == same {
			*depth++
		} else if *depth == 0 {
			if lineStart < 0 {
				lineStart = r.LineStart(i)
			}
			return lineStart + at, true
		} else {
			*depth--
		}
	}
	return 0, false
}

// scanBracketLineBackward scans line i on demand from maxCol (or end of line
// when maxCol < 0) down to 0 without allocating a per-line bracket summary.
func (ed *editor) scanBracketLineBackward(i, maxCol int, same, want byte, depth *int) (int, bool) {
	r := &ed.view.text
	var s string
	var at, lineStart int
	if l, ok := ed.view.lines.m[i]; ok {
		s = l.text
		at = len(s) - 1
		if maxCol >= 0 && maxCol < at {
			at = maxCol
		}
		if at < 0 {
			return 0, false
		}
		lineStart = -1
	} else {
		start, end := r.LineRange(i)
		lineLen := end - start
		at = lineLen - 1
		if maxCol >= 0 && maxCol < at {
			at = maxCol
		}
		if at < 0 {
			return 0, false
		}
		if lineLen > maxTokenize {
			found := -1
			chunksBack(r, start, start+at+1, func(pos int, chunk string) bool {
				for k := len(chunk) - 1; k >= 0; k-- {
					c := chunk[k]
					if c == same {
						*depth++
					} else if c == want {
						if *depth == 0 {
							found = pos + k
							return false
						}
						*depth--
					}
				}
				return true
			})
			return found, found >= 0
		}
		s = r.Slice(start, end)
		lineStart = start
	}
	toks := ed.view.lineTokens(i, s)
	ti := tokenIndexAt(toks, at)
	if ti == len(toks) {
		ti = len(toks) - 1
	}
	for ; at >= 0; at-- {
		c := s[at]
		if c != same && c != want {
			continue
		}
		for ti > 0 && toks[ti-1].End > at {
			ti--
		}
		if ti >= 0 && ti < len(toks) && toks[ti].End > at && !bracketToken(toks[ti].Kind) {
			continue
		}
		if c == same {
			*depth++
		} else if *depth == 0 {
			if lineStart < 0 {
				lineStart = r.LineStart(i)
			}
			return lineStart + at, true
		} else {
			*depth--
		}
	}
	return 0, false
}

// unmatchedOpenerLine scans line i backwards on demand from maxCol (or end of
// line when maxCol < 0) without allocating a per-line bracket summary.
func (ed *editor) unmatchedOpenerLine(i, maxCol int, opens, closes string, stack *[]byte) (int, int, bool) {
	r := &ed.view.text
	var s string
	var at, lineStart int
	if l, ok := ed.view.lines.m[i]; ok {
		s = l.text
		at = len(s) - 1
		if maxCol >= 0 && maxCol < at {
			at = maxCol
		}
		if at < 0 {
			return 0, 0, false
		}
		lineStart = -1
	} else {
		start, end := r.LineRange(i)
		lineLen := end - start
		at = lineLen - 1
		if maxCol >= 0 && maxCol < at {
			at = maxCol
		}
		if at < 0 {
			return 0, 0, false
		}
		if lineLen > maxTokenize {
			found, foundWhich := -1, -1
			chunksBack(r, start, start+at+1, func(pos int, chunk string) bool {
				for k := len(chunk) - 1; k >= 0; k-- {
					c := chunk[k]
					if indexByte(closes, c) >= 0 {
						*stack = append(*stack, c)
						continue
					}
					oj := indexByte(opens, c)
					if oj < 0 {
						continue
					}
					if n := len(*stack); n > 0 {
						if (*stack)[n-1] == closes[oj] {
							*stack = (*stack)[:n-1]
						}
						continue
					}
					found, foundWhich = pos+k, oj
					return false
				}
				return true
			})
			return found, foundWhich, found >= 0
		}
		s = r.Slice(start, end)
		lineStart = start
	}
	toks := ed.view.lineTokens(i, s)
	ti := tokenIndexAt(toks, at)
	if ti == len(toks) {
		ti = len(toks) - 1
	}
	for ; at >= 0; at-- {
		c := s[at]
		if indexByte(opens, c) < 0 && indexByte(closes, c) < 0 {
			continue
		}
		for ti > 0 && toks[ti-1].End > at {
			ti--
		}
		if ti >= 0 && ti < len(toks) && toks[ti].End > at && !bracketToken(toks[ti].Kind) {
			continue
		}
		if indexByte(closes, c) >= 0 {
			*stack = append(*stack, c)
			continue
		}
		oj := indexByte(opens, c)
		if oj < 0 {
			continue
		}
		if n := len(*stack); n > 0 {
			if (*stack)[n-1] == closes[oj] {
				*stack = (*stack)[:n-1]
			}
			continue
		}
		if lineStart < 0 {
			lineStart = r.LineStart(i)
		}
		return lineStart + at, oj, true
	}
	return 0, 0, false
}

// tokenIndexAt returns the index of the first token with End > col,
// or len(toks) if none.
func tokenIndexAt(toks []Token, col int) int {
	lo, hi := 0, len(toks)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if toks[mid].End <= col {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// chunksBack calls fn on consecutive leaf slices of [a, b) in reverse order
// (each with its starting byte offset) until fn returns false.
func chunksBack(r *rope.Text, a, b int, fn func(pos int, chunk string) bool) {
	const window = 4096
	type piece struct {
		pos int
		s   string
	}
	var buf [32]piece
	for end := b; end > a; {
		start := max(a, end-window)
		pieces := buf[:0]
		pos := start
		r.Chunks(start, end, func(s string) bool {
			pieces = append(pieces, piece{pos: pos, s: s})
			pos += len(s)
			return true
		})
		for j := len(pieces) - 1; j >= 0; j-- {
			if !fn(pieces[j].pos, pieces[j].s) {
				return
			}
		}
		end = start
	}
}

func hasAnyByte(s, a, b string) bool {
	for i := 0; i < len(s); i++ {
		if indexByte(a, s[i]) >= 0 || indexByte(b, s[i]) >= 0 {
			return true
		}
	}
	return false
}

func indexByte(s string, c byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}
