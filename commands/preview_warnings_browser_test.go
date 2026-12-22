package commands

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Warnings come from Studio with the fill. The preview shows them and the
// banner; only a row that could not be filled has no banner to show.
func TestPreviewWarningsBrowser(t *testing.T) {
	// Stands in for a script from a CDN: another origin than the preview.
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte(`window.gsap={globalTimeline:{pause:function(){},seek:function(){},duration:function(){return 3}}};`))
	}))
	t.Cleanup(external.Close)
	banner := `<html><head><script src="` + external.URL + `/gsap.min.js"></script></head><body>hoi</body></html>`
	const jsWarnings = `Array.from(document.querySelectorAll("#field-report ul.warn li")).map(function(l){return l.textContent}).join("|")`

	t.Run("a preview with render warnings still shows the render and lists the warnings", func(t *testing.T) {
		rep := simpleReport()
		rep.Rows[0].Warnings = []string{"extern bestand: " + external.URL + "/gsap.min.js", "tekst <b>past</b> niet"}
		_, base, _ := startBanner(t, rep, map[string]string{"rows/0/index.html": banner})
		ctx := browserFor(t)
		openPage(t, ctx, base+"/")

		if !jsBool(t, ctx, `(function(){var f=document.getElementById("banner-frame");return !f.hidden && f.getBoundingClientRect().width===300 && f.getAttribute("src").indexOf("/rows/0/index.html")>0 && document.getElementById("error-overlay").hidden})()`) {
			t.Error("the banner is not shown next to its warnings")
		}
		// The external script ran: the 3 seconds are its timeline.
		if got := jsString(t, ctx, `document.getElementById("scrubber").hidden + " " + document.getElementById("scrubber-range").max`); got != "false 3" {
			t.Errorf("scrubber hidden, max = %q: the external script did not run", got)
		}
		// Studio's own words, as text and not as HTML.
		if got, want := jsString(t, ctx, jsWarnings), rep.Rows[0].Warnings[0]+"|"+rep.Rows[0].Warnings[1]; got != want {
			t.Errorf("warnings = %q, want %q", got, want)
		}
		if got := jsString(t, ctx, `document.querySelector("#field-report ul.warn").previousElementSibling.textContent`); got != "Waarschuwingen" {
			t.Errorf("heading = %q", got)
		}
	})

	t.Run("the preview adds no warning of its own about an external file", func(t *testing.T) {
		_, base, _ := startBanner(t, simpleReport(), map[string]string{"rows/0/index.html": banner})
		ctx := browserFor(t)
		openPage(t, ctx, base+"/")
		if got := jsString(t, ctx, `document.getElementById("field-report").textContent`); got != "VeldrapportGeen opmerkingen." {
			t.Errorf("report = %q", got)
		}
	})
}
