package editor

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestBracketSummaryCacheOffscreenNoRelex is a regression test verifying that
// repeated edits on a single line do not re-lex unchanged off-screen lines
// during enclosingBrackets.
func TestBracketSummaryCacheOffscreenNoRelex(t *testing.T) {
	// Build a 1,500-line Go file where line 1,200 is inside no enclosing
	// brackets (forcing unmatchedOpener to scan back bracketScanLines lines
	// across off-screen lines containing strings, comments, and brackets).
	var b strings.Builder
	b.WriteString("package p\n\n")
	for i := range 1500 {
		fmt.Fprintf(&b, "var v%d = f(\"str(%d)\", /* cmt */ %d) // line %d\n", i, i, i, i)
	}

	var offscreenCalls int
	measuring := false
	base := *LanguageNamed("go")
	inner := base.Tokenizer
	base.Tokenizer = TokenizerFunc(func(line string, state uint64, tokens []Token) ([]Token, uint64) {
		if measuring {
			// Lines 0..1149 are well above the viewport centered at line 1200.
			// Format is "var v<N> = ... // line <N>".
			if idx := strings.LastIndex(line, "// line "); idx >= 0 {
				var n int
				if _, err := fmt.Sscanf(line[idx:], "// line %d", &n); err == nil && n < 1150 {
					offscreenCalls++
				}
			}
		}
		return inner.Tokenize(line, state, tokens)
	})

	st := &State{Buffer: NewBuffer(b.String())}
	st.Buffer.SetLanguage(&base)
	tt := newTester(func() { focus(View(st).Style(fillStyle)) }, 800, 600)
	tt.SetScale(2)
	// Highlight the whole buffer up front.
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	off := st.Buffer.Offset(Pos{Line: 1200, Col: 0})
	st.Select(off, off)
	tt.Frame()

	// Warm-up populated cached bracket summaries for off-screen scanned lines.
	if len(st.ed.view.bracketLines.m) < 500 {
		t.Fatalf("expected off-screen bracket summaries to be cached, got %d entries", len(st.ed.view.bracketLines.m))
	}

	// Repeated edits on line 1200 must never re-lex unchanged off-screen lines
	// during enclosingBrackets.
	measuring = true
	for i := range 10 {
		if i%2 == 0 {
			tt.Type("x")
		} else {
			tt.Key(0, ui.KeyBackspace)
		}
	}
	if offscreenCalls != 0 {
		t.Fatalf("repeated single-line edits re-lexed %d unchanged off-screen lines, want 0", offscreenCalls)
	}
}

// TestBracketSummaryCacheMultilineStateToggle verifies that opening and closing
// multiline block comments and raw strings invalidates cached off-screen
// bracket summaries when their highlighter start state changes.
func TestBracketSummaryCacheMultilineStateToggle(t *testing.T) {
	// Outer brace on line 2, inner lines 3..80, closing brace on line 81.
	// Line 5 is the toggle line; line 70 is far enough to be off-screen when
	// scrolled to line 5 (and vice versa).
	var b strings.Builder
	b.WriteString("package p\n\nfunc f() {\n")
	b.WriteString("\ta := 1\n") // line 3
	b.WriteString("\t// toggle\n")
	for i := range 70 {
		fmt.Fprintf(&b, "\tx%d := g(%d)\n", i, i)
	}
	b.WriteString("\tinner := (1 + 2)\n") // line 75
	b.WriteString("}\n")

	st := &State{Buffer: NewBuffer(b.String())}
	st.Buffer.SetLanguage(LanguageNamed("go"))
	tt := newTester(func() { focus(View(st).Style(fillStyle)) }, 800, 300)
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)

	innerLine := 75
	innerOpen := st.Buffer.Offset(Pos{Line: innerLine, Col: strings.Index(st.Buffer.Line(innerLine), "(")})
	innerClose := st.Buffer.Offset(Pos{Line: innerLine, Col: strings.Index(st.Buffer.Line(innerLine), ")")})
	caretInInner := innerOpen + 2

	st.Select(caretInInner, caretInInner)
	tt.Frame()
	o, c, ok := st.ed.enclosingBrackets(caretInInner)
	if !ok || o.Start != innerOpen || c.Start != innerClose {
		t.Fatalf("before comment: got (%+v, %+v, %v), want (%d, %d, true)", o, c, ok, innerOpen, innerClose)
	}

	// Open a multiline block comment on line 4: line 75's '(' and ')' are now
	// inside a comment, so enclosingBrackets must not match them.
	toggleOff := st.Buffer.Offset(Pos{Line: 4, Col: 0})
	st.Buffer.Edit(Edit{Start: toggleOff, End: toggleOff, Text: "/*"})
	st.ed.sync()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	caretAfter := caretInInner + 2
	if o, c, ok := st.ed.enclosingBrackets(caretAfter); ok {
		t.Fatalf("inside block comment: expected no enclosing brackets, got (%+v, %+v)", o, c)
	}

	// Remove "/*" to restore code state: '(' and ')' on line 75 must match again.
	st.Buffer.Edit(Edit{Start: toggleOff, End: toggleOff + 2, Text: ""})
	st.ed.sync()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	o, c, ok = st.ed.enclosingBrackets(caretInInner)
	if !ok || o.Start != innerOpen || c.Start != innerClose {
		t.Fatalf("after removing comment: got (%+v, %+v, %v), want (%d, %d, true)", o, c, ok, innerOpen, innerClose)
	}

	// Open a multiline raw string on line 4: line 75's '(' and ')' are now
	// inside a raw string, so enclosingBrackets must not match them.
	st.Buffer.Edit(Edit{Start: toggleOff, End: toggleOff, Text: "s := `"})
	st.ed.sync()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	caretInRaw := caretInInner + len("s := `")
	if o, c, ok := st.ed.enclosingBrackets(caretInRaw); ok {
		t.Fatalf("inside raw string: expected no enclosing brackets, got (%+v, %+v)", o, c)
	}

	// Remove the raw string opener and confirm matching is restored.
	st.Buffer.Edit(Edit{Start: toggleOff, End: toggleOff + len("s := `"), Text: ""})
	st.ed.sync()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	o, c, ok = st.ed.enclosingBrackets(caretInInner)
	if !ok || o.Start != innerOpen || c.Start != innerClose {
		t.Fatalf("after removing raw string: got (%+v, %+v, %v), want (%d, %d, true)", o, c, ok, innerOpen, innerClose)
	}
}

// TestBracketSummaryCacheLineShifts verifies that inserting and deleting lines
// shifts cached bracket summaries accurately.
func TestBracketSummaryCacheLineShifts(t *testing.T) {
	var b strings.Builder
	b.WriteString("package p\n\n")
	for i := range 5 {
		fmt.Fprintf(&b, "var a%d = %d\n", i, i)
	}
	b.WriteString("func outer() {\n") // line 7
	for i := range 60 {
		fmt.Fprintf(&b, "\tv%d := %d\n", i, i)
	}
	b.WriteString("}\n") // line 68

	st := &State{Buffer: NewBuffer(b.String())}
	st.Buffer.SetLanguage(LanguageNamed("go"))
	tt := newTester(func() { focus(View(st).Style(fillStyle)) }, 800, 300)
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)

	checkEnclosing := func(wantOpenLine, wantCloseLine, caretLine int) {
		t.Helper()
		caret := st.Buffer.Offset(Pos{Line: caretLine, Col: 1})
		o, c, ok := st.ed.enclosingBrackets(caret)
		wantOpen := st.Buffer.Offset(Pos{Line: wantOpenLine, Col: len(st.Buffer.Line(wantOpenLine)) - 1})
		wantClose := st.Buffer.Offset(Pos{Line: wantCloseLine, Col: 0})
		if !ok || o.Start != wantOpen || c.Start != wantClose {
			t.Fatalf("caret line %d: got (%+v, %+v, %v), want open=%d (line %d) close=%d (line %d)",
				caretLine, o, c, ok, wantOpen, wantOpenLine, wantClose, wantCloseLine)
		}
	}

	// Populate the cache with lines 7..68.
	st.Select(st.Buffer.Offset(Pos{Line: 60, Col: 1}), st.Buffer.Offset(Pos{Line: 60, Col: 1}))
	tt.Frame()
	checkEnclosing(7, 68, 60)
	if _, ok := st.ed.view.bracketLines.m[7]; !ok {
		t.Fatal("expected line 7 to be cached")
	}

	// Insert 3 lines at line 2 -> line 7 shifts to 10, line 68 shifts to 71.
	ins := st.Buffer.Offset(Pos{Line: 2, Col: 0})
	st.Buffer.Edit(Edit{Start: ins, End: ins, Text: "// 1\n// 2\n// 3\n"})
	st.ed.sync()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	if _, ok := st.ed.view.bracketLines.m[10]; !ok {
		t.Fatal("expected cached line 7 to shift to line 10")
	}
	checkEnclosing(10, 71, 63)

	// Delete 2 lines starting at line 2 -> line 10 shifts to 8, line 71 shifts to 69.
	delStart := st.Buffer.Offset(Pos{Line: 2, Col: 0})
	delEnd := st.Buffer.Offset(Pos{Line: 4, Col: 0})
	st.Buffer.Edit(Edit{Start: delStart, End: delEnd, Text: ""})
	st.ed.sync()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	if _, ok := st.ed.view.bracketLines.m[8]; !ok {
		t.Fatal("expected cached line 10 to shift to line 8")
	}
	checkEnclosing(8, 69, 61)
}

// TestBracketSummaryCacheBounded verifies that the per-line cache stays capped
// at maxBracketLineCache entries even when scanning across a large file.
func TestBracketSummaryCacheBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("package p\n\n")
	for i := range 5000 {
		fmt.Fprintf(&b, "var x%d = (%d)\n", i, i)
	}
	st := &State{Buffer: NewBuffer(b.String())}
	st.Buffer.SetLanguage(LanguageNamed("go"))
	tt := newTester(func() { focus(View(st).Style(fillStyle)) }, 800, 400)
	tt.Frame()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)

	for _, line := range []int{1000, 2000, 3000, 4000, 4900} {
		off := st.Buffer.Offset(Pos{Line: line, Col: 0})
		st.ed.enclosingBrackets(off)
		if n := len(st.ed.view.bracketLines.m); n > maxBracketLineCache {
			t.Fatalf("cache size %d exceeded cap %d after scanning at line %d", n, maxBracketLineCache, line)
		}
	}
	if len(st.ed.view.bracketLines.m) == 0 {
		t.Fatal("expected non-empty bracket line cache")
	}
}

// customCommentHighlighter is a custom non-tokenHighlighter that treats lines
// at or after a line containing "HIDE" as comments.
type customCommentHighlighter struct {
	text  Snapshot
	final bool
}

func (h *customCommentHighlighter) Edit(_, new Snapshot, _ []Change) { h.text = new }
func (h *customCommentHighlighter) Highlight(int, time.Duration) bool {
	return h.final
}
func (h *customCommentHighlighter) Tokens(i int, text string, dst []Token) ([]Token, bool) {
	kind := TokenText
	for line := 0; line <= i && line < h.text.LineCount(); line++ {
		if strings.Contains(h.text.Line(line), "HIDE") {
			kind = TokenComment
			break
		}
	}
	if len(text) > 0 {
		dst = append(dst, Token{End: len(text), Kind: kind})
	}
	return dst, h.final
}

// TestBracketSummaryCacheInvalidation verifies cache resets on highlighter
// changes, buffer switches, and custom non-tokenHighlighter edits.
func TestBracketSummaryCacheInvalidation(t *testing.T) {
	h := &customCommentHighlighter{final: true}
	customLang := &Language{
		Name:     "Custom",
		Brackets: []BracketPair{{Open: "(", Close: ")"}},
		Tokenizer: HighlighterFunc(func(text Snapshot, _ func()) Highlighter {
			h.text = text
			return h
		}),
	}
	st := &State{Buffer: NewBuffer("(\nline1\nline2\n(inner)\n)\n")}
	st.Buffer.SetLanguage(customLang)
	tt := newTester(func() { focus(View(st).Style(fillStyle)) }, 600, 300)
	tt.Frame()

	// Populate cache for lines 0..3.
	innerCaret := st.Buffer.Offset(Pos{Line: 3, Col: 2})
	o, c, ok := st.ed.enclosingBrackets(innerCaret)
	if !ok || o.Start != st.Buffer.Offset(Pos{Line: 3, Col: 0}) || c.Start != st.Buffer.Offset(Pos{Line: 3, Col: 6}) {
		t.Fatalf("initial custom highlighter match: got (%+v, %+v, %v)", o, c, ok)
	}
	if len(st.ed.view.bracketLines.m) == 0 {
		t.Fatal("expected cached entries for custom highlighter")
	}

	// Edit line 1 to add "HIDE": custom highlighter must invalidate entries at
	// or after line 1, while keeping line 0.
	line1Start := st.Buffer.Offset(Pos{Line: 1, Col: 0})
	st.Buffer.Edit(Edit{Start: line1Start, End: line1Start, Text: "HIDE "})
	st.ed.sync()
	if _, kept := st.ed.view.bracketLines.m[0]; !kept {
		t.Fatal("expected line 0 before first edited line to stay cached")
	}
	if _, stale := st.ed.view.bracketLines.m[3]; stale {
		t.Fatal("expected line 3 at/after first edited line to be invalidated for custom highlighter")
	}
	innerCaretAfter := st.Buffer.Offset(Pos{Line: 3, Col: 2})
	if o, c, ok := st.ed.enclosingBrackets(innerCaretAfter); ok {
		t.Fatalf("after HIDE: expected no enclosing brackets, got (%+v, %+v)", o, c)
	}

	// Switching highlighter (SetLanguage) must reset the entire cache.
	st.Buffer.SetLanguage(LanguageNamed("go"))
	st.ed.view.followHighlighter()
	if len(st.ed.view.bracketLines.m) != 0 {
		t.Fatalf("expected empty bracket line cache after language change, got %d entries", len(st.ed.view.bracketLines.m))
	}

	// Repopulate and switch buffer via setBuffer: must reset the cache.
	st.ed.enclosingBrackets(innerCaretAfter)
	if len(st.ed.view.bracketLines.m) == 0 {
		t.Fatal("expected cache to repopulate")
	}
	st.ed.view.setBuffer(NewBuffer("func a() {}\n"))
	if len(st.ed.view.bracketLines.m) != 0 {
		t.Fatalf("expected empty bracket line cache after setBuffer, got %d entries", len(st.ed.view.bracketLines.m))
	}
	if st.ed.view.bracketLines.bytes != 0 {
		t.Fatalf("expected 0 cached bytes after setBuffer, got %d", st.ed.view.bracketLines.bytes)
	}
}

func sumBracketCacheBytes(c *bracketLineCache) int {
	total := 0
	for _, e := range c.m {
		total += summaryBytes(e.brackets)
	}
	return total
}

// TestBracketSummaryCacheLongLineFirstPair is a regression test for a 1 MiB
// line of 524,288 "()" pairs: cold-cache matchBracket(0) must find offsets 0
// and 1 via on-demand scanning without building or caching a full line summary.
func TestBracketSummaryCacheLongLineFirstPair(t *testing.T) {
	line := strings.Repeat("()", 524_288)
	st := &State{Buffer: NewBuffer(line)}
	st.Buffer.SetLanguage(LanguageNamed("go"))
	tt := newTester(func() { focus(View(st).Style(fillStyle)) }, 800, 300)
	tt.Frame()
	// Cold cache: clear both line layout cache and bracket summary cache.
	st.ed.view.lines.m = nil
	st.ed.view.bracketLines.reset()

	o, c, ok := st.ed.matchBracket(0)
	if !ok || o != 0 || c != 1 {
		t.Fatalf("matchBracket(0) = (%d, %d, %v), want (0, 1, true)", o, c, ok)
	}
	if len(st.ed.view.bracketLines.m) != 0 || st.ed.view.bracketLines.bytes != 0 {
		t.Fatalf("oversized line should not be cached: entries=%d bytes=%d",
			len(st.ed.view.bracketLines.m), st.ed.view.bracketLines.bytes)
	}

	// Backward match on the last pair must also stay uncached and accurate.
	last := len(line) - 1
	o, c, ok = st.ed.matchBracket(last)
	if !ok || o != last-1 || c != last {
		t.Fatalf("matchBracket(%d) = (%d, %d, %v), want (%d, %d, true)", last, o, c, ok, last-1, last)
	}
	if len(st.ed.view.bracketLines.m) != 0 || st.ed.view.bracketLines.bytes != 0 {
		t.Fatalf("oversized line should not be cached after backward match: entries=%d bytes=%d",
			len(st.ed.view.bracketLines.m), st.ed.view.bracketLines.bytes)
	}

	// Enclosing brackets on the first pair must also work without caching.
	openR, closeR, ok := st.ed.enclosingBrackets(1)
	if !ok || openR.Start != 0 || closeR.Start != 1 {
		t.Fatalf("enclosingBrackets(1) = (%+v, %+v, %v), want (0, 1, true)", openR, closeR, ok)
	}

	// Edit near the start of the long line and confirm matching tracks the edit.
	st.Buffer.Edit(Edit{Start: 1, End: 1, Text: "x"})
	st.ed.sync()
	o, c, ok = st.ed.matchBracket(0)
	if !ok || o != 0 || c != 2 {
		t.Fatalf("after edit matchBracket(0) = (%d, %d, %v), want (0, 2, true)", o, c, ok)
	}

	// Verify cold-cache matchBracket(0) does not allocate a full line summary
	// (only tiny bracketPairs strings, ~4 allocs / 10 B).
	allocs := testing.AllocsPerRun(10, func() {
		st.ed.view.lines.m = nil
		st.ed.view.bracketLines.reset()
		o, c, ok := st.ed.matchBracket(0)
		if !ok || o != 0 || c != 2 {
			t.Fatalf("alloc check matchBracket(0) = (%d, %d, %v), want (0, 2, true)", o, c, ok)
		}
	})
	if allocs > 8 {
		t.Fatalf("cold-cache matchBracket(0) on 1 MiB line did %.0f allocs/run, want <= 8", allocs)
	}
}

// TestBracketSummaryCacheDenseLineStringsCommentsEdits verifies that a line
// shorter than maxBracketLineBytes but denser than maxBracketsPerLine falls
// back to on-demand scanning without caching while preserving matching across
// strings, comments, multi-line scans, and edits.
func TestBracketSummaryCacheDenseLineStringsCommentsEdits(t *testing.T) {
	dense := `("()") /* ( */ ` + strings.Repeat("()", maxBracketsPerLine)
	if len(dense) > maxBracketLineBytes {
		t.Fatalf("test setup error: dense line len %d exceeds maxBracketLineBytes %d", len(dense), maxBracketLineBytes)
	}
	src := "package p\nfunc f() {\n\t_ = " + dense + "\n}\n"
	st := &State{Buffer: NewBuffer(src)}
	st.Buffer.SetLanguage(LanguageNamed("go"))
	tt := newTester(func() { focus(View(st).Style(fillStyle)) }, 800, 300)
	tt.Frame()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	st.ed.view.bracketLines.reset()

	denseStart := st.Buffer.Offset(Pos{Line: 2, Col: len("\t_ = ")})
	// '(' at denseStart must skip "()" inside the string literal and match ')' at denseStart+5.
	o, c, ok := st.ed.matchBracket(denseStart)
	if !ok || o != denseStart || c != denseStart+5 {
		t.Fatalf("dense forward match = (%d, %d, %v), want (%d, %d, true)", o, c, ok, denseStart, denseStart+5)
	}
	// Backward match from denseStart+5 must also skip the string literal and match denseStart.
	o, c, ok = st.ed.matchBracket(denseStart + 5)
	if !ok || o != denseStart || c != denseStart+5 {
		t.Fatalf("dense backward match = (%d, %d, %v), want (%d, %d, true)", o, c, ok, denseStart, denseStart+5)
	}
	if _, cached := st.ed.view.bracketLines.m[2]; cached {
		t.Fatal("dense line 2 should not be cached in bracketLines")
	}

	// Multi-line scan across the dense line (ignoring the unmatched '(' inside /* ( */)
	// must match the outer '{' on line 1 with '}' on line 3.
	braceOpen := st.Buffer.Offset(Pos{Line: 1, Col: len("func f() ")})
	braceClose := st.Buffer.Offset(Pos{Line: 3, Col: 0})
	o, c, ok = st.ed.matchBracket(braceClose)
	if !ok || o != braceOpen || c != braceClose {
		t.Fatalf("multiline across dense line = (%d, %d, %v), want (%d, %d, true)", o, c, ok, braceOpen, braceClose)
	}

	// Enclosing brackets on line 3 before '}' must find the outer '{' across line 2.
	openR, closeR, ok := st.ed.enclosingBrackets(braceClose)
	if !ok || openR.Start != braceOpen || closeR.Start != braceClose {
		t.Fatalf("enclosing across dense line = (%+v, %+v, %v), want (%d, %d, true)", openR, closeR, ok, braceOpen, braceClose)
	}

	// Open a multiline block comment before line 2: brackets on line 2 become
	// comments and matching must reflect the edit.
	line1End := st.Buffer.Offset(Pos{Line: 2, Col: 0})
	st.Buffer.Edit(Edit{Start: line1End, End: line1End, Text: "/*\n"})
	st.ed.sync()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)
	shiftedDenseStart := st.Buffer.Offset(Pos{Line: 3, Col: len("\t_ = ")})
	if openR, closeR, ok := st.ed.enclosingBrackets(shiftedDenseStart + 1); ok && openR.Start == shiftedDenseStart {
		t.Fatalf("dense line inside block comment should not match: got (%+v, %+v)", openR, closeR)
	}
}

// TestBracketSummaryCacheByteBudget verifies that bracketLineCache enforces
// maxBracketCacheBytes even when the entry count is well below maxBracketLineCache,
// and keeps its tracked byte count exact across edits and line shifts.
func TestBracketSummaryCacheByteBudget(t *testing.T) {
	// Each line has 200 brackets (<= maxBracketsPerLine), so each cached summary
	// costs 64 + 200*8 = 1,664 bytes. 400 lines would take ~650 KiB > 256 KiB
	// while remaining far below maxBracketLineCache (2,048 entries).
	pairs := strings.Repeat("()", 100)
	var b strings.Builder
	b.WriteString("package p\n")
	for range 400 {
		b.WriteString(pairs)
		b.WriteByte('\n')
	}

	st := &State{Buffer: NewBuffer(b.String())}
	st.Buffer.SetLanguage(LanguageNamed("go"))
	tt := newTester(func() { focus(View(st).Style(fillStyle)) }, 800, 300)
	tt.Frame()
	st.ed.view.advanceSyntax(st.ed.view.text.LineCount(), time.Hour)

	c := &st.ed.view.bracketLines
	for line := 1; line <= 400; line++ {
		off := st.Buffer.Offset(Pos{Line: line, Col: 0})
		o, cl, ok := st.ed.matchBracket(off)
		if !ok || o != off || cl != off+1 {
			t.Fatalf("line %d matchBracket = (%d, %d, %v), want (%d, %d, true)", line, o, cl, ok, off, off+1)
		}
		if c.bytes > maxBracketCacheBytes {
			t.Fatalf("line %d: cached bytes %d exceeded budget %d", line, c.bytes, maxBracketCacheBytes)
		}
		if len(c.m) > maxBracketLineCache {
			t.Fatalf("line %d: cached entries %d exceeded cap %d", line, len(c.m), maxBracketLineCache)
		}
		if want := sumBracketCacheBytes(c); c.bytes != want {
			t.Fatalf("line %d: tracked bytes %d != actual %d", line, c.bytes, want)
		}
	}
	if len(c.m) == 0 || len(c.m) >= 400 {
		t.Fatalf("expected byte budget eviction to keep 0 < entries < 400, got %d (bytes=%d)", len(c.m), c.bytes)
	}

	// Single-line edit (no line shift) must keep tracked bytes exact.
	editOff := st.Buffer.Offset(Pos{Line: 390, Col: 0})
	st.Buffer.Edit(Edit{Start: editOff, End: editOff, Text: " "})
	st.ed.sync()
	if want := sumBracketCacheBytes(c); c.bytes != want {
		t.Fatalf("after single-line edit: tracked bytes %d != actual %d", c.bytes, want)
	}

	// Line-inserting edit (line shift) must keep tracked bytes exact.
	st.Buffer.Edit(Edit{Start: editOff, End: editOff, Text: "// new\n"})
	st.ed.sync()
	if want := sumBracketCacheBytes(c); c.bytes != want {
		t.Fatalf("after line-shift edit: tracked bytes %d != actual %d", c.bytes, want)
	}
}
