package commands

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// externalBanner is a banner that loads its GSAP from another origin than the
// preview, as from a CDN, and the address of that script.
func externalBanner(t *testing.T) (banner, scriptURL string) {
	t.Helper()
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte(`window.gsap={globalTimeline:{pause:function(){},seek:function(){},duration:function(){return 3}}};`))
	}))
	t.Cleanup(external.Close)
	scriptURL = external.URL + "/gsap.min.js"
	return `<html><head><script src="` + scriptURL + `"></script></head><body>hoi</body></html>`, scriptURL
}

// Warnings come from Studio with the fill. The preview shows them and the
// banner; only a row that could not be filled has no banner to show.
func TestPreviewWithRenderWarningsStillShowsRenderAndListsWarnings(t *testing.T) {
	banner, scriptURL := externalBanner(t)
	const jsWarnings = `Array.from(document.querySelectorAll("#field-report ul.warn li")).map(function(l){return l.textContent}).join("|")`

	rep := simpleReport()
	rep.Rows[0].Warnings = []string{"extern bestand: " + scriptURL, "tekst <b>past</b> niet"}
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
}

func TestPreviewWarningsBrowser(t *testing.T) {
	banner, _ := externalBanner(t)
	t.Run("the preview adds no warning of its own about an external file", func(t *testing.T) {
		_, base, _ := startBanner(t, simpleReport(), map[string]string{"rows/0/index.html": banner})
		ctx := browserFor(t)
		openPage(t, ctx, base+"/")
		if got := jsString(t, ctx, `document.getElementById("field-report").textContent`); got != "VeldrapportGeen opmerkingen." {
			t.Errorf("report = %q", got)
		}
	})
}
