package editor

import (
	"testing"
)

func TestFindInSelectionScopeAcrossReplaceAndUndo(t *testing.T) {
	t.Run("replace all then undo keeps matches at start of selection", func(t *testing.T) {
		ct := newEditorTest(t, "", "[foo bar foo]\nfoo")
		f := &ct.st.ed.find
		ct.run(FindInSelection)
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		if n, _ := ct.st.FindMatches(); n != 2 {
			t.Fatalf("initial matches = %d, want 2", n)
		}

		f.replace = "quux"
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()
		if got := ct.st.Buffer.String(); got != "quux bar quux\nfoo" {
			t.Fatalf("after replaceAll: %q", got)
		}

		ct.run(Undo)
		ct.tt.Frame()
		if got := ct.st.Buffer.String(); got != "foo bar foo\nfoo" {
			t.Fatalf("after undo: %q", got)
		}
		if n, _ := ct.st.FindMatches(); n != 2 {
			t.Fatalf("matches after undo = %d (scope=%v), want 2", n, f.scope)
		}

		f.replace = "baz"
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()
		if got := ct.st.Buffer.String(); got != "baz bar baz\nfoo" {
			t.Fatalf("after second replaceAll: %q, want %q", got, "baz bar baz\nfoo")
		}
	})

	t.Run("chained find and replace in same selection keeps leading replacement", func(t *testing.T) {
		ct := newEditorTest(t, "", "[foo bar foo]\nfoo")
		f := &ct.st.ed.find
		ct.run(FindInSelection)
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		f.replace = "bar"
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()

		ct.st.SetFindQuery(FindQuery{Text: "bar", CaseSensitive: true})
		if n, _ := ct.st.FindMatches(); n != 3 {
			t.Fatalf("chained search for \"bar\" found %d matches (scope=%v), want 3", n, f.scope)
		}
		f.replace = "baz"
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()
		if got := ct.st.Buffer.String(); got != "baz baz baz\nfoo" {
			t.Fatalf("after chained replaceAll: %q, want %q", got, "baz baz baz\nfoo")
		}
	})

	t.Run("replacing entire single-match selection does not collapse scope", func(t *testing.T) {
		ct := newEditorTest(t, "", "[foo] foo")
		f := &ct.st.ed.find
		ct.run(FindInSelection)
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		f.replace = "foobar"
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()
		if got := ct.st.Buffer.String(); got != "foobar foo" {
			t.Fatalf("after replaceAll: %q", got)
		}

		ct.st.SetFindQuery(FindQuery{Text: "foobar", CaseSensitive: true})
		if n, _ := ct.st.FindMatches(); n != 1 {
			t.Fatalf("matches for replacement in single-match scope = %d (scope=%v), want 1", n, f.scope)
		}

		ct.run(Undo)
		ct.tt.Frame()
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		if n, _ := ct.st.FindMatches(); n != 1 {
			t.Fatalf("matches after undo in single-match scope = %d (scope=%v), want 1", n, f.scope)
		}
	})

	t.Run("replaceOne then undo keeps leading match in selection", func(t *testing.T) {
		ct := newEditorTest(t, "", "[foo bar foo]\nfoo")
		f := &ct.st.ed.find
		ct.run(FindInSelection)
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		f.replace = "quux"
		ct.tt.Frame()

		// Select first match and replace it.
		f.step(&ct.st.ed, 1)
		f.replaceOne(&ct.st.ed)
		ct.tt.Frame()
		if got := ct.st.Buffer.String(); got != "quux bar foo\nfoo" {
			t.Fatalf("after replaceOne: %q", got)
		}

		ct.run(Undo)
		ct.tt.Frame()
		if n, _ := ct.st.FindMatches(); n != 2 {
			t.Fatalf("matches after undo of replaceOne = %d (scope=%v), want 2", n, f.scope)
		}
	})

	t.Run("adjacent multi-selections stay separate across replace all", func(t *testing.T) {
		ct := newEditorTest(t, "", "[foo][foo] foo")
		f := &ct.st.ed.find
		ct.run(FindInSelection)
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		f.replace = "quux"
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()
		if got := ct.st.Buffer.String(); got != "quuxquux foo" {
			t.Fatalf("after replaceAll: %q", got)
		}

		ct.st.SetFindQuery(FindQuery{Text: "quux", CaseSensitive: true})
		if n, _ := ct.st.FindMatches(); n != 2 {
			t.Fatalf("matches across adjacent scopes = %d (scope=%v), want 2", n, f.scope)
		}
		f.replace = "z"
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()
		if got := ct.st.Buffer.String(); got != "zz foo" {
			t.Fatalf("after chained replaceAll on adjacent scopes: %q, want %q", got, "zz foo")
		}
	})

	t.Run("insertion right before selection stays outside scope", func(t *testing.T) {
		ct := newEditorTest(t, "", "[foo bar]")
		f := &ct.st.ed.find
		ct.run(FindInSelection)
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		if n, _ := ct.st.FindMatches(); n != 1 {
			t.Fatalf("initial matches = %d, want 1", n)
		}

		ct.st.Buffer.Edit(Edit{Start: 0, End: 0, Text: "foo "})
		ct.tt.Frame()
		if n, _ := ct.st.FindMatches(); n != 1 {
			t.Fatalf("insertion before scope pulled outside text in: matches=%d scope=%v", n, f.scope)
		}
	})

	t.Run("deleting entire selection collapses scope", func(t *testing.T) {
		ct := newEditorTest(t, "", "[foo] foo")
		f := &ct.st.ed.find
		ct.run(FindInSelection)
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		f.replace = ""
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()
		if len(f.scope) != 1 || !f.scope[0].empty() {
			t.Fatalf("scope after deleting entire selection = %v, want empty", f.scope)
		}
		if n, _ := ct.st.FindMatches(); n != 0 {
			t.Fatalf("matches after deleting entire selection = %d, want 0", n)
		}
	})

	t.Run("reversed selection preserves leading replacement and undo", func(t *testing.T) {
		ct := newEditorTest(t, "", "foo bar foo\nfoo")
		ct.st.Select(11, 0) // anchor=11, head=0 (reversed)
		ct.tt.Frame()
		f := &ct.st.ed.find
		ct.run(FindInSelection)
		ct.st.SetFindQuery(FindQuery{Text: "foo", CaseSensitive: true})
		f.replace = "quux"
		f.replaceAll(&ct.st.ed)
		ct.tt.Frame()

		ct.run(Undo)
		ct.tt.Frame()
		if n, _ := ct.st.FindMatches(); n != 2 {
			t.Fatalf("matches after undo with reversed selection = %d (scope=%v), want 2", n, f.scope)
		}
	})
}
