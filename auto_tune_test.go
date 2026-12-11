package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

func TestRankWidths(t *testing.T) {
	base := measuredWidth{width: "auto", rows: makeWidthSamples(70, 60, 25, 8)}
	clear := measuredWidth{width: "20", rows: makeWidthSamples(90, 65, 8, 9)}
	close := measuredWidth{width: "40", rows: makeWidthSamples(71, 60, 25, 8)}
	if got := rankWidths([]measuredWidth{base, clear, close}); got != "20" {
		t.Fatalf("clear improvement = %q", got)
	}
	if got := rankWidths([]measuredWidth{base, close}); got != "auto" {
		t.Fatalf("near tie should keep the baseline, got %q", got)
	}
}

func makeWidthSamples(down, up, latency float64, replies int) []measurement {
	row := measurement{Down: down, Up: up, LatencyP95: latency, Replies: replies}
	return []measurement{row, row, row}
}

func TestTuningRecoveryKeepsOriginalWidth(t *testing.T) {
	a := application{network: networkInfo{Gateway: "192.168.0.1"}, history: loadHistory(filepath.Join(t.TempDir(), "measurements.jsonl"))}
	if err := a.saveTuningRecovery(routerSnapshot{Width: "auto", Channel: "6"}); err != nil {
		t.Fatal(err)
	}
	if err := a.saveTuningRecovery(routerSnapshot{Width: "20", Channel: "6"}); !os.IsExist(err) {
		t.Fatalf("second run should leave the first recovery record intact, got %v", err)
	}
	data, err := os.ReadFile(a.recoveryPath())
	if err != nil || string(data) != "{\"host\":\"192.168.0.1\",\"width\":\"auto\",\"channel\":\"6\"}\n" {
		t.Fatalf("recovery changed: %q, %v", data, err)
	}
}

func startTestRouter(t *testing.T) (*routerBrowser, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	executable := os.Getenv("WIFI_TUNER_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set WIFI_TUNER_TEST_CHROMIUM to run the browser integration test")
	}
	var stored, writes atomic.Int32
	stored.Store(40)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/width" {
			switch r.URL.Query().Get("value") {
			case "20MHz":
				stored.Store(20)
			case "20/40MHz":
				stored.Store(40)
			default:
				t.Error("unexpected setting submitted")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			writes.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		width := "20/40MHz"
		if stored.Load() == 20 {
			width = "20MHz"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, routerTestPage, width)
	}))
	t.Cleanup(server.Close)

	allocator, closeBrowser := chromedp.NewExecAllocator(context.Background(),
		chromedp.ExecPath(executable), chromedp.Headless, chromedp.NoSandbox, chromedp.NoFirstRun)
	t.Cleanup(closeBrowser)
	ctx, closeTab := chromedp.NewContext(allocator)
	t.Cleanup(closeTab)
	timer := time.AfterFunc(45*time.Second, closeBrowser)
	t.Cleanup(func() { timer.Stop() })
	if err := chromedp.Run(ctx, chromedp.Navigate(server.URL)); err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	js, err := webFiles.Open("web/router-control.js")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = js.Close() })
	script, err := io.ReadAll(js)
	if err != nil {
		t.Fatal(err)
	}
	browser := &routerBrowser{ctx: ctx, host: target.Hostname(), script: string(script)}
	return browser, &stored, &writes
}

func TestRouterControlPersistsAndRestoresWidth(t *testing.T) {
	browser, stored, writes := startTestRouter(t)
	ctx := browser.ctx
	a := application{network: networkInfo{Gateway: browser.host}, history: loadHistory(filepath.Join(t.TempDir(), "measurements.jsonl"))}
	baseline, err := browser.read(ctx, "read")
	if err != nil || baseline.Width != "auto" || baseline.Channel != "6" {
		t.Fatalf("could not read original setting: %+v, %v", baseline, err)
	}
	if err := a.saveTuningRecovery(baseline); err != nil {
		t.Fatal(err)
	}
	if err := browser.apply(ctx, baseline, "20"); err != nil {
		t.Fatal(err)
	}
	if stored.Load() != 20 || writes.Load() != 1 {
		t.Fatal("candidate was not saved exactly once")
	}
	if err := browser.apply(ctx, baseline, "auto"); err == nil || writes.Load() != 1 {
		t.Fatal("stale baseline must not submit a write")
	}
	if err := a.restoreTuning(browser); err != nil {
		t.Fatal(err)
	}
	if stored.Load() != 40 || writes.Load() != 2 {
		t.Fatal("recovery did not save the original setting")
	}
	if _, err := os.Stat(a.recoveryPath()); !os.IsNotExist(err) {
		t.Fatal("verified recovery should remove the journal")
	}
}

func TestTuneAppliesOnlyReproducedImprovement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the USB test substitute uses a POSIX shell")
	}
	for _, keep := range []bool{true, false} {
		name := "revert after final measurement"
		if keep {
			name = "retain verified improvement"
		}
		t.Run(name, func(t *testing.T) {
			browser, stored, writes := startTestRouter(t)
			temp := t.TempDir()
			if err := os.WriteFile(filepath.Join(temp, "adb"), []byte(testADBCommands), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", temp+string(os.PathListSeparator)+os.Getenv("PATH"))
			a := application{device: "192.168.0.1:17843", network: networkInfo{Gateway: browser.host},
				history: loadHistory(filepath.Join(temp, "measurements.jsonl"))}
			a.adb.tuning = true
			baseline, err := browser.read(browser.ctx, "read")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(browser.ctx, 30*time.Second)
			collected := make(chan struct{})
			go func() {
				defer close(collected)
				var prev string
				round := 0
				for waitContext(ctx, 30*time.Millisecond) == nil {
					a.adb.mu.Lock()
					job := a.adb.job
					if job != nil && job.status.Phase == "measuring" && job.id != prev {
						prev = job.id
						round++
						sample := adbMetrics{Down: 60, Up: 50, Latency: 18, LatencyP95: 30, Replies: 8}
						if round == 2 || (round == 3 && keep) {
							sample = adbMetrics{Down: 100, Up: 85, Latency: 3, LatencyP95: 5, Replies: 9}
						}
						job.result <- []adbMetrics{sample, sample, sample}
					}
					a.adb.mu.Unlock()
				}
			}()
			_, err = a.evaluateTuning(ctx, browser, baseline, "リビング")
			cancel()
			<-collected
			if err != nil {
				t.Fatal(err)
			}
			if history := a.history.list(); len(history) != 9 {
				t.Fatalf("saved %d out of 9 measurements", len(history))
			}
			if keep && (stored.Load() != 20 || writes.Load() != 1) {
				t.Fatalf("verified winner was not retained: width %d, writes %d", stored.Load(), writes.Load())
			}
			if !keep && (stored.Load() != 40 || writes.Load() != 2) {
				t.Fatalf("failed confirmation did not restore baseline: width %d, writes %d", stored.Load(), writes.Load())
			}
		})
	}
}

const testADBCommands = `#!/bin/sh
[ "$1" = "-d" ] || exit 1
shift
case "$*" in
  get-state) printf 'device\n' ;;
  'shell getprop ro.product.model') printf 'Pixel 6a\n' ;;
  'shell cmd wifi status') printf 'Wifi is connected to test\nWifiInfo: BSSID: 02:12:23:34:45:56, Frequency: 2437MHz\n' ;;
  'shell ip -o -4 addr show dev wlan0') printf 'wlan0 inet 192.168.0.60/24\n' ;;
  'shell am start'*) printf 'Status: ok\n' ;;
  *) exit 1 ;;
esac
`

const routerTestPage = `<!doctype html><meta charset="utf-8">
<p>Archer AX23V v1.0</p>
<div id="channelwidth-2g">
  <label class="widget-fieldlabel">2.4GHzチャンネル幅:</label>
  <input class="combobox-text" readonly value="%s">
  <a class="combobox-switch" href="#width">選択</a>
  <div class="combobox-lists" hidden><ul>
    <li class="combobox-list"><label><span class="text">20/40MHz</span></label></li>
    <li class="combobox-list"><label><span class="text">20MHz</span></label></li>
  </ul></div>
</div>
<div id="channel-2g">
  <label class="widget-fieldlabel">2.4GHzチャンネル:</label>
  <input class="combobox-text" readonly value="6">
</div>
<div id="save-data" hidden><button><span class="button-text">保存</span></button></div>
<div id="global-combobox-options" hidden></div>
<script>
const list = document.getElementById("global-combobox-options");
const width = document.querySelector("#channelwidth-2g input");
const save = document.getElementById("save-data");
document.querySelector(".combobox-switch").onclick = (event) => {
  event.preventDefault();
  list.innerHTML = document.querySelector(".combobox-lists").innerHTML;
  list.setAttribute("data-shown", "channelwidth-2g");
  list.hidden = false;
};
list.onclick = (event) => {
  width.value = event.target.closest("label").textContent;
  list.hidden = true;
  save.hidden = false;
};
save.onclick = () => {
  fetch("/width?value=" + encodeURIComponent(width.value), { method: "POST" });
  save.hidden = true;
};
</script>`
