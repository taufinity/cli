package commands

import (
	"fmt"
	"strings"
	"testing"
)

func TestPreviewRefillMessage(t *testing.T) {
	failing := func(index int, label string) bannerRow {
		return bannerRow{Index: index, Label: label, Error: &bannerRowError{
			File: "index.html", Line: 12, Message: "onbekend filter: geenfilter",
		}}
	}

	t.Run("row_error_printed", func(t *testing.T) {
		rep := &bannerReport{Rows: []bannerRow{{Index: 0, Label: "regel 2"}, failing(1, "regel 3")}}
		got := bannerRefillMessage(rep)
		want := "Regel 3 kan niet worden gevuld: index.html:12 onbekend filter: geenfilter"
		if got != want {
			t.Errorf("got %q want %q", got, want)
		}
	})
	t.Run("clean_refill_says_ververst", func(t *testing.T) {
		rep := &bannerReport{Rows: []bannerRow{{Index: 0, Label: "voorbeeld"}, {Index: 1, Label: "leeg"}}}
		if got := bannerRefillMessage(rep); got != "Ververst." {
			t.Errorf("got %q", got)
		}
		if got := bannerRefillMessage(nil); got != "Ververst." {
			t.Errorf("nil report: %q", got)
		}
	})
	t.Run("many_errors_capped", func(t *testing.T) {
		rep := &bannerReport{}
		for i := 0; i < 8; i++ {
			rep.Rows = append(rep.Rows, failing(i, fmt.Sprintf("regel %d", i+2)))
		}
		lines := strings.Split(bannerRefillMessage(rep), "\n")
		if len(lines) != 6 {
			t.Fatalf("%d lines: %q", len(lines), lines)
		}
		if lines[4] != "Regel 6 kan niet worden gevuld: index.html:12 onbekend filter: geenfilter" || lines[5] != "en 3 meer" {
			t.Errorf("lines %q", lines)
		}
	})
}
