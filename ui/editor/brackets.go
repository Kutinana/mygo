package editor

import (
	"slices"
	"strings"
)

// Bracket matching, outside strings and comments by the tokens of the
// lines, within a bounded scan as Zed bounds its queries.

const (
	bracketScanLines    = 1000
	bracketScanBytes    = 64 << 10
	maxBracketLineCache = 2048
)

// lineBracket is a single-byte code-token bracket on a line.
type lineBracket struct {
	col int
	ch  byte
}

// lineBracketSummary caches the code-token brackets of a line along with
// the highlighter start state they were computed from.
type lineBracketSummary struct {
	state    uint64
	brackets []lineBracket
	used     uint64
}

// bracketLineCache keeps compact per-line bracket summaries across edits,
// bounded to maxBracketLineCache entries.
type bracketLineCache struct {
	m      map[int]lineBracketSummary
	opens  string
	closes string
	stamp  uint64
}

func (c *bracketLineCache) reset() {
	c.m = nil
	c.opens = ""
	c.closes = ""
	c.stamp = 0
}

func (c *bracketLineCache) evict() {
	if len(c.m) < maxBracketLineCache {
		return
	}
	const half = maxBracketLineCache / 2
	if c.stamp > half {
		cutoff := c.stamp - half
		for k, e := range c.m {
			if e.used <= cutoff {
				delete(c.m, k)
			}
		}
	}
	if len(c.m) >= maxBracketLineCache {
		for k := range c.m {
			delete(c.m, k)
			if len(c.m) <= half {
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
			bs := ed.view.lineBrackets(i, opens, closes)
			for _, b := range bs {
				if i == line && b.col < startCol {
					continue
				}
				if b.ch == same {
					depth++
				} else if b.ch == want {
					if depth == 0 {
						return r.LineStart(i) + b.col, true
					}
					depth--
				}
			}
		}
	} else {
		end := max(0, line-bracketScanLines, r.LineOf(off-bracketScanBytes))
		for i := line; i >= end; i-- {
			bs := ed.view.lineBrackets(i, opens, closes)
			for j := len(bs) - 1; j >= 0; j-- {
				b := bs[j]
				if i == line && b.col > startCol {
					continue
				}
				if b.ch == same {
					depth++
				} else if b.ch == want {
					if depth == 0 {
						return r.LineStart(i) + b.col, true
					}
					depth--
				}
			}
		}
	}
	return 0, false
}

// lineBrackets returns the cached code-token brackets of line i, computing
// and caching them on a miss or highlighter state change.
func (v *view) lineBrackets(i int, opens, closes string) []lineBracket {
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
		return e.brackets
	}
	var s string
	if l, ok := v.lines.m[i]; ok {
		s = l.text
	} else {
		s = v.text.Line(i)
	}
	var bs []lineBracket
	cacheable := true
	if hasAnyByte(s, opens, closes) {
		var toks []Token
		toks, cacheable = v.lineTokensCacheable(i, s)
		var buf [16]lineBracket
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
			out = append(out, lineBracket{col: k, ch: ch})
		}
		if len(out) > 0 {
			bs = slices.Clone(out)
		}
	}
	if cacheable {
		if c.m == nil {
			c.m = make(map[int]lineBracketSummary)
		}
		c.stamp++
		if _, exists := c.m[i]; !exists {
			c.evict()
		}
		c.m[i] = lineBracketSummary{state: state, brackets: bs, used: c.stamp}
	}
	return bs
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
		bs := ed.view.lineBrackets(i, opens, closes)
		for j := len(bs) - 1; j >= 0; j-- {
			b := bs[j]
			if i == line && b.col > startCol {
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
			return r.LineStart(i) + b.col, oj, true
		}
	}
	return 0, 0, false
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
