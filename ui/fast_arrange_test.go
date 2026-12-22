package ui

import (
	"fmt"
	"strings"
	"testing"

	sty "github.com/egoist/mygo/style"
)

func TestFastArrangeScrollViewSameHeight(t *testing.T) {
	const nRows = 3000
	v := newLiveRows(nRows)
	tt := NewTester(v.view, 800, 600)
	e := tt.e

	// Locate the ScrollView (second child of the root Column).
	col := e.n(e.root).first
	sv := e.n(e.n(col).first).next
	if sv == 0 || e.ext[sv] == nil {
		t.Fatalf("failed to locate ScrollView node (col=%d sv=%d)", col, sv)
	}
	initContentW := e.ext[sv].contentW
	initContentH := e.ext[sv].contentH
	initSpans := 0
	if e.ext[sv].flow != nil {
		initSpans = len(e.ext[sv].flow.spans)
	}
	if initSpans != nRows {
		t.Fatalf("initial flowIndex spans = %d, want %d", initSpans, nRows)
	}

	// 1. Update an offscreen (deferred) row multiple times with unchanged height.
	// Neither contentHeightFast nor streamColumn should rescan the 3,000 rows.
	for i := range 3 {
		before := tt.Stats()
		v.labels[nRows/2].Set(fmt.Sprintf("Changed %d", i))
		tt.Frame()
		d := diff(tt.Stats(), before)
		if d.Arranged > 1 {
			t.Fatalf("offscreen iter %d: Arranged = %d, want <= 1 (ScrollView must not rescan)", i, d.Arranged)
		}
		if d.Measured > 10 {
			t.Fatalf("offscreen iter %d: Measured = %d, want <= 10 (contentHeightFast must not rescan)", i, d.Measured)
		}
		if !nearF(e.ext[sv].contentW, initContentW) || !nearF(e.ext[sv].contentH, initContentH) {
			t.Fatalf("offscreen iter %d: content = (%v, %v), want (%v, %v)",
				i, e.ext[sv].contentW, e.ext[sv].contentH, initContentW, initContentH)
		}
		if e.ext[sv].flow == nil || len(e.ext[sv].flow.spans) != nRows {
			t.Fatalf("offscreen iter %d: flowIndex spans invalid after fast arrange", i)
		}
	}

	// 2. Update an onscreen (non-deferred) row multiple times with unchanged height.
	for i := range 3 {
		before := tt.Stats()
		v.labels[2].Set(fmt.Sprintf("Visible %d", i))
		tt.Frame()
		d := diff(tt.Stats(), before)
		if d.Arranged != 1 {
			t.Fatalf("onscreen iter %d: Arranged = %d, want 1 (only dirty Row arranged)", i, d.Arranged)
		}
		if d.Measured > 10 {
			t.Fatalf("onscreen iter %d: Measured = %d, want <= 10", i, d.Measured)
		}
		if !nearF(e.ext[sv].contentW, initContentW) || !nearF(e.ext[sv].contentH, initContentH) {
			t.Fatalf("onscreen iter %d: content = (%v, %v), want (%v, %v)",
				i, e.ext[sv].contentW, e.ext[sv].contentH, initContentW, initContentH)
		}
	}

	// 3. Compare full geometry against a freshly laid-out tree with identical labels.
	ref := newLiveRows(nRows)
	ref.labels[nRows/2].Set("Changed 2")
	ref.labels[2].Set("Visible 2")
	refT := NewTester(ref.view, 800, 600)
	refCol := refT.e.n(refT.e.root).first
	refSV := refT.e.n(refT.e.n(refCol).first).next

	if !nearF(e.ext[sv].contentW, refT.e.ext[refSV].contentW) || !nearF(e.ext[sv].contentH, refT.e.ext[refSV].contentH) {
		t.Errorf("content size mismatch vs full layout: got (%v,%v), want (%v,%v)",
			e.ext[sv].contentW, e.ext[sv].contentH, refT.e.ext[refSV].contentW, refT.e.ext[refSV].contentH)
	}
	c1, c2 := e.n(sv).first, refT.e.n(refSV).first
	for i := 0; c1 != 0 && c2 != 0; i++ {
		n1, n2 := e.n(c1), refT.e.n(c2)
		if !nearF(n1.x, n2.x) || !nearF(n1.y, n2.y) || !nearF(n1.w, n2.w) || !nearF(n1.h, n2.h) {
			t.Fatalf("row %d geometry mismatch: got (%v,%v %vx%v), want (%v,%v %vx%v)",
				i, n1.x, n1.y, n1.w, n1.h, n2.x, n2.y, n2.w, n2.h)
		}
		c1, c2 = n1.next, n2.next
	}
	if c1 != 0 || c2 != 0 {
		t.Fatalf("row count mismatch vs full layout (c1=%d c2=%d)", c1, c2)
	}
}

func TestFastArrangeScrollViewHeightChangeFallback(t *testing.T) {
	checkWrapFallback := func(t *testing.T, nRows, targetIdx int) {
		t.Helper()
		labels := make([]*Signal[string], nRows)
		for i := range nRows {
			labels[i] = NewSignal(fmt.Sprintf("Row %d", i))
		}
		tt := NewTester(func() {
			Column().Style(sty.Width(sty.Fill), sty.Height(sty.Fill)).Children(func() {
				ScrollView().Children(func() {
					for i, l := range labels {
						Row().Label(fmt.Sprintf("row-%d", i)).Style(sty.Gap(8), sty.Padding(4, 8)).Children(func() {
							Text(l).Style(sty.Grow(1))
							Button("Open")
						})
					}
				})
			})
		}, 400, 300)
		e := tt.e
		col := e.n(e.root).first
		sv := e.n(col).first

		rowIDs := make([]nodeID, 0, nRows)
		for c := e.n(sv).first; c != 0; c = e.n(c).next {
			rowIDs = append(rowIDs, c)
		}
		if len(rowIDs) != nRows {
			t.Fatalf("got %d rows, want %d", len(rowIDs), nRows)
		}

		origContentH := e.ext[sv].contentH
		origRowH := e.n(rowIDs[targetIdx]).h
		origY := make([]float32, nRows)
		for i, id := range rowIDs {
			origY[i] = e.n(id).y
		}

		// Update target label to long text that wraps onto multiple lines.
		longText := strings.Repeat("wrapping line content ", 12)
		labels[targetIdx].Set(longText)
		tt.Frame()

		newRowH := e.n(rowIDs[targetIdx]).h
		delta := newRowH - origRowH
		if delta <= 0 {
			t.Fatalf("expected wrapped row height to grow: before=%v after=%v", origRowH, newRowH)
		}
		if got := e.ext[sv].contentH; !nearF(got, origContentH+delta) {
			t.Errorf("contentH after wrap = %v, want %v (delta=%v)", got, origContentH+delta, delta)
		}
		for i, id := range rowIDs {
			wantY := origY[i]
			if i > targetIdx {
				wantY += delta
			}
			if gotY := e.n(id).y; !nearF(gotY, wantY) {
				t.Fatalf("row %d y after wrap = %v, want %v", i, gotY, wantY)
			}
		}

		// Shrink back to single line and verify rows and contentH return cleanly.
		labels[targetIdx].Set(fmt.Sprintf("Row %d", targetIdx))
		tt.Frame()
		if got := e.ext[sv].contentH; !nearF(got, origContentH) {
			t.Errorf("contentH after shrink = %v, want %v", got, origContentH)
		}
		for i, id := range rowIDs {
			if gotY := e.n(id).y; !nearF(gotY, origY[i]) {
				t.Fatalf("row %d y after shrink = %v, want %v", i, gotY, origY[i])
			}
		}
	}

	t.Run("onscreen row wraps and shifts siblings", func(t *testing.T) {
		checkWrapFallback(t, 20, 2)
	})
	t.Run("offscreen deferred row wraps and shifts siblings", func(t *testing.T) {
		checkWrapFallback(t, 100, 60)
	})
}
