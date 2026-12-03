package commands

import (
	"bytes"
	"testing"

	"github.com/chromedp/chromedp"
	"golang.org/x/image/font/gofont/goregular"
)

// A Windows checkout gives the embedded page CRLF line endings. The page's
// CSP hash must still match what the browser hashes, or no page script runs.
func TestPreviewPageCRLFBrowser(t *testing.T) {
	orig := bannerPageHTML
	crlf := bytes.ReplaceAll(bytes.ReplaceAll(orig, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
	if bytes.Equal(crlf, orig) {
		t.Fatal("conversion to CRLF changed nothing")
	}
	bannerPageHTML = crlf
	t.Cleanup(func() { bannerPageHTML = orig })

	t.Run("rows_appear", func(t *testing.T) {
		files := map[string]string{}
		for _, i := range []string{"0", "1", "2"} {
			files["rows/"+i+"/index.html"] = "<html><body>" + i + "</body></html>"
		}
		_, base, _ := startBanner(t, threeRows(), files)
		ctx := browserFor(t)
		openPage(t, ctx, base+"/")
		got := jsString(t, ctx, jsOptions)
		if got != "regel 2 · Koude Haven|regel 3 · Kaas & Liefde|regel 4 · De Zwarte Molen" {
			t.Fatalf("options = %q", got)
		}
	})

	t.Run("banner_font_and_json", func(t *testing.T) {
		html := `<html><head><style>@font-face{font-family:X;src:url(f.ttf)}</style></head><body style="font-family:X">hi<script>
window.addEventListener("load", function () {
  var out = {};
  document.fonts.load("16px X").then(function (f) { out.font = f.length; }).catch(function (e) { out.font = "err " + e; })
  .then(function () {
    return fetch("data.json").then(function (r) { return r.text(); }).then(function (t) { out.fetch = t; }).catch(function (e) { out.fetch = "err " + e; });
  })
  .then(function () { setInterval(function () { parent.postMessage({type: "cors-probe", out: out}, "*"); }, 100); });
});
</script></body></html>`
		_, base, _ := startBanner(t, simpleReport(), map[string]string{
			"rows/0/index.html": html,
			"rows/0/f.ttf":      string(goregular.TTF),
			"rows/0/data.json":  `{"ok":1}`,
		})
		ctx := browserFor(t)
		if err := chromedp.Run(ctx, chromedp.Navigate(base+"/")); err != nil {
			t.Fatal(err)
		}
		if err := chromedp.Run(ctx, chromedp.Evaluate(`window.addEventListener("message", function (e) {
  if (e.data && e.data.type === "cors-probe") window.__probe = JSON.stringify(e.data.out);
}); true`, nil)); err != nil {
			t.Fatal(err)
		}
		waitJS(t, ctx, `!!window.__probe`)
		var got string
		if err := chromedp.Run(ctx, chromedp.Evaluate(`window.__probe`, &got)); err != nil {
			t.Fatal(err)
		}
		if want := `{"font":1,"fetch":"{\"ok\":1}"}`; got != want {
			t.Fatalf("banner font/fetch = %s, want %s", got, want)
		}
	})
}
