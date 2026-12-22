package commands

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// miniGSAP copies the three things of GSAP 3's root timeline that decide
// whether scrubbing works (gsap.js 3.12.5: _removeFromParent, Animation.totalTime
// and the creation of _globalTimeline):
//   - the root removes an animation that has finished, while autoRemoveChildren
//     is true;
//   - seeking a running animation moves its start on the root, so that it is at
//     that time at the root's CURRENT time;
//   - seeking the root only draws the animations still on it.
//
// The preview's own findings with the real library are in docs/preview-seek.md.
const miniGSAP = `(function(){
var root={autoRemoveChildren:true,ts:1,time:0,kids:[],
 pause:function(){this.ts=0;return this},
 duration:function(){return this.kids.reduce(function(m,k){return Math.max(m,k.start+k.dur)},0)},
 seek:function(t){this.time=t;this.kids.slice().forEach(draw);return this}};
function draw(k){if(!k.ts)return;show(k,root.time-k.start);
 if(root.ts&&root.time-k.start>=k.dur&&root.autoRemoveChildren)root.kids.splice(root.kids.indexOf(k),1)}
function show(k,l){k.el.style.transform="translateX("+k.x*Math.min(1,Math.max(0,l/k.dur))+"px)"}
var last=performance.now();
(function tick(){var n=performance.now();if(root.ts){root.seek(root.time+(n-last)/1000)}last=n;requestAnimationFrame(tick)})();
window.gsap={globalTimeline:root,to:function(sel,v){
 var k={el:document.querySelector(sel),x:v.x,dur:v.duration,ts:1,start:root.time,
  pause:function(){this.ts=0;return this},
  seek:function(t){if(this.ts){this.start=root.time-t;if(root.kids.indexOf(this)<0)root.kids.push(this)}show(this,t);return this}};
 root.kids.push(k);return k}};
})();`

// seekGSAP is the library the banners below load. TAUFINITY_TEST_GSAP names a
// real gsap.min.js to run the same tests against; without it the copy above is
// used, so the suite needs no download.
func seekGSAP(t *testing.T) string {
	t.Helper()
	p := os.Getenv("TAUFINITY_TEST_GSAP")
	if p == "" {
		return miniGSAP
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// seekPage opens a banner whose #b moves 100 px to the right; the banner
// reports where #b is, since the page cannot look inside it.
func seekPage(t *testing.T, script string) chromedpCtx {
	t.Helper()
	banner := `<html><head><script>` + seekGSAP(t) + `</script></head><body style="margin:0"><div id="b" style="width:10px;height:10px"></div><script>
var b=document.getElementById("b");
function put(x){b.style.transform="translateX("+x+"px)"}
(function say(){parent.postMessage({type:"test-x",x:b.getBoundingClientRect().left},"*");requestAnimationFrame(say)})();
` + script + `</script></body></html>`
	_, base, _ := startBanner(t, simpleReport(), map[string]string{"rows/0/index.html": banner})
	ctx := browserFor(t)
	openPage(t, ctx, base+"/")
	if err := chromedp.Run(ctx, chromedp.Evaluate(`window.addEventListener("message",function(e){if(e.data&&e.data.type==="test-x")window.testX=e.data.x})`, nil)); err != nil {
		t.Fatal(err)
	}
	return ctx
}

// scrubTo moves the range input as a person does and waits for #b to be at x.
func scrubTo(t *testing.T, ctx chromedpCtx, sec, x float64) {
	t.Helper()
	if err := chromedp.Run(ctx, chromedp.Evaluate(fmt.Sprintf(`(function(){var r=document.getElementById("scrubber-range");r.value="%g";r.dispatchEvent(new Event("input"))})()`, sec), nil)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond) // it must stay there, not pass by
	var got float64
	if err := chromedp.Run(ctx, chromedp.Evaluate(`window.testX`, &got)); err != nil {
		t.Fatal(err)
	}
	if got < x-6 || got > x+6 {
		t.Errorf("scrubbed to %g s: #b is at %.1f px, want about %g", sec, got, x)
	}
}

const jsScrubberShown = `!document.getElementById("scrubber").hidden`

func TestSeekingWorksAfterPlaybackEnded(t *testing.T) {
	scripts := map[string]string{
		"gsap only": `gsap.to("#b",{x:100,duration:0.4,ease:"none"});`,
		// The hook seeks a timeline that is still on GSAP's root.
		"hook that seeks a gsap animation": `var a=gsap.to("#b",{x:100,duration:0.4,ease:"none"});window.__taufinityDuration=0.4;window.__taufinitySeek=function(t){a.seek(t)};`,
		"hook without gsap":                `put(100);window.__taufinityDuration=0.4;window.__taufinitySeek=function(t){put(t/0.4*100)};`,
	}
	if os.Getenv("TAUFINITY_TEST_GSAP") != "" { // the copy has no timelines
		scripts["finished timeline"] = `gsap.timeline().to("#b",{x:100,duration:0.4,ease:"none"});`
		scripts["hook that seeks a finished timeline"] = `var tl=gsap.timeline().to("#b",{x:100,duration:0.4,ease:"none"});window.__taufinityDuration=0.4;window.__taufinitySeek=function(t){tl.seek(t)};`
	}
	for name, script := range scripts {
		t.Run(name, func(t *testing.T) {
			ctx := seekPage(t, script)
			waitJS(t, ctx, jsScrubberShown+` && window.testX > 99`)
			time.Sleep(600 * time.Millisecond) // well past the end
			scrubTo(t, ctx, 0.2, 50)
			scrubTo(t, ctx, 0.1, 25)
			scrubTo(t, ctx, 0.3, 75)
			scrubTo(t, ctx, 0, 0)
		})
	}

	t.Run("TestLateSeekRegistrationStillScrubbed", TestLateSeekRegistrationStillScrubbed)
}

// It also runs as a subtest of TestSeekingWorksAfterPlaybackEnded: the check on
// this pair asks for both names under that one test.
func TestLateSeekRegistrationStillScrubbed(t *testing.T) {
	t.Run("hook after load", func(t *testing.T) {
		ctx := seekPage(t, `delete window.gsap;setTimeout(function(){window.__taufinityDuration=2;window.__taufinitySeek=function(t){put(t/2*100)}},700);`)
		waitJS(t, ctx, jsScrubberShown)
		if got := jsString(t, ctx, `document.getElementById("scrubber-range").max + " " + document.getElementById("scrubber-note").hidden + " " + document.querySelector('input[name="render-format"][value="gif"]').disabled`); got != "2 true false" {
			t.Errorf("max, note hidden, gif disabled = %q, want 2 true false", got)
		}
		scrubTo(t, ctx, 1, 50)
		scrubTo(t, ctx, 0.5, 25)
	})
	t.Run("gsap after the hook", func(t *testing.T) {
		// A script from outside that arrives late: the hook drives nothing here.
		ctx := seekPage(t, `var g=window.gsap;delete window.gsap;window.__taufinityDuration=0.4;window.__taufinitySeek=function(){};
				setTimeout(function(){window.gsap=g;g.globalTimeline.seek(0);g.to("#b",{x:100,duration:0.4,ease:"none"})},700);`)
		waitJS(t, ctx, `window.testX > 99`)
		time.Sleep(300 * time.Millisecond)
		scrubTo(t, ctx, 0.2, 50)
		scrubTo(t, ctx, 0, 0)
	})
}

func TestPreviewSeekBrowser(t *testing.T) {
	t.Run("the slider keeps its place when the hook arrives", func(t *testing.T) {
		ctx := seekPage(t, `window.gsap.to("#b",{x:100,duration:2,ease:"none"});setTimeout(function(){window.__taufinitySeek=function(){}},1200);`)
		scrubTo(t, ctx, 1, 50)
		time.Sleep(1500 * time.Millisecond)
		if got := jsString(t, ctx, `document.getElementById("scrubber-range").value`); !strings.HasPrefix(got, "1") {
			t.Errorf("slider jumped to %s", got)
		}
	})
}
