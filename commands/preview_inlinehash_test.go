package commands

import "testing"

func TestInlineHashMatchesBrowserNewlines(t *testing.T) {
	page := func(body string) []byte { return []byte("<html><script>" + body + "</script></html>") }
	lf := inlineHash(page("a\nb\n"), "script")

	t.Run("lf_unchanged", func(t *testing.T) {
		if got := inlineHash(page("a\nb\n"), "script"); got != lf || got == "'none'" {
			t.Fatalf("hash = %q", got)
		}
		// Different text must still give a different hash.
		if inlineHash(page("a\nc\n"), "script") == lf {
			t.Fatal("hash ignores content")
		}
	})
	t.Run("crlf_same_as_lf", func(t *testing.T) {
		if got := inlineHash(page("a\r\nb\r\n"), "script"); got != lf {
			t.Fatalf("crlf hash %q != lf hash %q", got, lf)
		}
	})
	t.Run("lone_cr_same_as_lf", func(t *testing.T) {
		if got := inlineHash(page("a\rb\r"), "script"); got != lf {
			t.Fatalf("cr hash %q != lf hash %q", got, lf)
		}
	})
}
