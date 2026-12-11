package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type tuningStatus struct {
	Phase    string   `json:"phase"`
	Message  string   `json:"message"`
	Baseline string   `json:"baseline,omitempty"`
	Channel  string   `json:"channel,omitempty"`
	Options  []string `json:"options,omitempty"`
	Recovery bool     `json:"recovery"`
	Busy     bool     `json:"busy"`
	Browser  bool     `json:"browser"`
}

type tuningController struct {
	mu       sync.Mutex
	browser  *routerBrowser
	status   tuningStatus
	prepared routerSnapshot
	cancel   context.CancelFunc
}

type recoveryRecord struct {
	Host    string `json:"host"`
	Width   string `json:"width"`
	Channel string `json:"channel"`
}

type tuneRequest struct {
	Place    string `json:"place"`
	Approved bool   `json:"approved"`
}

func (a *application) tuningAvailable() bool {
	gateway := net.ParseIP(a.network.Gateway)
	return !a.demo && a.device != "" && a.network.Wired &&
		gateway != nil && gateway.To4() != nil && gateway.IsPrivate()
}

func (a *application) recoveryPath() string {
	return filepath.Join(filepath.Dir(a.history.path), "tuning-recovery.json")
}

func (a *application) getTuningStatus(w http.ResponseWriter, r *http.Request) {
	a.tuner.mu.Lock()
	status := a.tuner.status
	status.Browser = a.tuner.browser != nil && a.tuner.browser.ctx.Err() == nil
	a.tuner.mu.Unlock()
	_, err := os.Stat(a.recoveryPath())
	status.Recovery = !os.IsNotExist(err)
	if status.Message == "" {
		status.Message = "管理用ブラウザを開いて、AX23Vにログインしてください。"
	}
	sendJSON(w, status)
}

func (a *application) controlTuning(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-WiFi-Console") != "1" {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if !a.tuningAvailable() {
		http.Error(w, "Wired local connection required", http.StatusServiceUnavailable)
		return
	}
	action := r.PathValue("action")
	if !slices.Contains([]string{"open", "check", "run", "stop", "restore"}, action) {
		http.NotFound(w, r)
		return
	}
	var params tuneRequest
	if action == "run" {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&params); err != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "Invalid input", http.StatusBadRequest)
			return
		}
		params.Place = strings.TrimSpace(params.Place)
		if !params.Approved || params.Place == "" || !validText(params.Place, 30) {
			http.Error(w, "Invalid input", http.StatusBadRequest)
			return
		}
	}

	a.tuner.mu.Lock()
	defer a.tuner.mu.Unlock()
	if action == "stop" && a.tuner.cancel != nil {
		a.tuner.cancel()
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if a.tuner.status.Busy {
		http.Error(w, "Tuning already in progress", http.StatusConflict)
		return
	}
	browser := a.tuner.browser
	if action != "open" && (browser == nil || browser.ctx.Err() != nil) {
		http.Error(w, "Management browser unavailable", http.StatusConflict)
		return
	}
	_, pending := os.Stat(a.recoveryPath())
	switch action {
	case "open":
		a.tuner.status = tuningStatus{Phase: "opening", Busy: true, Message: "管理用ブラウザを起動中…"}
		a.tuner.prepared = routerSnapshot{}
		go a.openTuningBrowser(browser)
	case "check":
		a.tuner.status = tuningStatus{Phase: "checking", Busy: true, Message: "管理画面の項目を確認中…"}
		a.tuner.prepared = routerSnapshot{}
		go a.checkTuningBrowser(browser)
	case "run":
		if !os.IsNotExist(pending) || a.tuner.status.Phase != "ready" {
			http.Error(w, "Preflight or recovery required", http.StatusConflict)
			return
		}
		a.adb.mu.Lock()
		active := a.adb.job
		pixelBusy := active != nil && active.status.Phase != "done" && active.status.Phase != "error"
		if pixelBusy {
			a.adb.mu.Unlock()
			http.Error(w, "USB measurement already in progress", http.StatusConflict)
			return
		}
		a.adb.tuning = true
		a.adb.mu.Unlock()

		baseline := a.tuner.prepared
		a.tuner.status = tuningStatus{Busy: true, Phase: "running", Message: "基準を測定する準備中…", Baseline: baseline.Width, Channel: baseline.Channel}
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Minute)
		a.tuner.cancel = cancel
		go a.runTuning(ctx, browser, baseline, params.Place)
	case "restore":
		if os.IsNotExist(pending) {
			http.Error(w, "No recovery required", http.StatusConflict)
			return
		}
		a.tuner.status = tuningStatus{Busy: true, Phase: "restoring", Message: "保存していた帯域幅に戻しています…"}
		go func() {
			if err := a.restoreTuning(browser); err != nil {
				a.setTuningStatus("error", err.Error(), false)
			} else {
				a.setTuningStatus("done", "元の帯域幅に戻し、管理画面で確認しました。", false)
			}
		}()
	default:
		http.Error(w, "Tuning is not running", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (a *application) setTuningStatus(phase, message string, busy bool) {
	a.tuner.mu.Lock()
	defer a.tuner.mu.Unlock()
	a.tuner.status.Phase = phase
	a.tuner.status.Message = message
	a.tuner.status.Busy = busy
}

func (a *application) openTuningBrowser(old *routerBrowser) {
	if old != nil {
		old.cancel()
	}
	script, err := fs.ReadFile(a.web, "router-control.js")
	if err != nil {
		a.setTuningStatus("error", "管理画面の操作ファイルを読み込めません。", false)
		return
	}
	browser, err := openRouterBrowser(a.network.Gateway, string(script))
	if err != nil {
		a.setTuningStatus("error", err.Error(), false)
		return
	}
	a.tuner.mu.Lock()
	defer a.tuner.mu.Unlock()
	a.tuner.browser = browser
	a.tuner.status = tuningStatus{Phase: "login", Message: "開いたブラウザでログインし、「詳細設定 → ワイヤレス → ワイヤレス設定」を開いてから、準備を確認します。"}
}

func (a *application) checkTuningBrowser(browser *routerBrowser) {
	snapshot, err := browser.read(context.Background(), "read")
	if err != nil {
		a.setTuningStatus("error", err.Error(), false)
		return
	}
	if len(snapshot.Options) < 2 {
		a.setTuningStatus("error", "管理画面で比較できる2.4GHzチャンネル幅の候補を2件以上確認できません。", false)
		return
	}
	a.tuner.mu.Lock()
	defer a.tuner.mu.Unlock()
	a.tuner.prepared = snapshot
	a.tuner.status = tuningStatus{Phase: "ready", Message: "2.4GHzの現在の設定と候補を確認しました。Pixelを2.4GHzにつなぎ、測定する場所を入力してください。",
		Baseline: snapshot.Width, Channel: snapshot.Channel, Options: snapshot.Options}
}

func (a *application) saveTuningRecovery(snapshot routerSnapshot) error {
	path := a.recoveryPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	encodeErr := json.NewEncoder(f).Encode(recoveryRecord{Host: a.network.Gateway, Width: snapshot.Width, Channel: snapshot.Channel})
	if encodeErr == nil {
		encodeErr = f.Sync()
	}
	err = errors.Join(encodeErr, f.Close())
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func (a *application) restoreTuning(browser *routerBrowser) error {
	data, err := os.ReadFile(a.recoveryPath())
	if os.IsNotExist(err) {
		return nil
	}
	var original recoveryRecord
	if err != nil || json.Unmarshal(data, &original) != nil || original.Host != a.network.Gateway ||
		!(measurement{Band: "2.4 GHz", Width: original.Width, Channel: original.Channel}).validWiFiSettings() ||
		original.Width == "" || original.Channel == "" {
		return errors.New("元の帯域幅を読み込めません。管理画面で試験前の値を確認してください。")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	state, err := browser.reload(ctx)
	if err != nil || state.Channel != original.Channel {
		return fmt.Errorf("元の%sへの復元を確認できません。ワイヤレス設定を開き、「元の幅に戻す」を押してください。", widthName(original.Width))
	}
	if err := browser.apply(ctx, state, original.Width); err != nil {
		return fmt.Errorf("元の%sへの復元を確認できません。%s", widthName(original.Width), err.Error())
	}
	if err := os.Remove(a.recoveryPath()); err != nil {
		return errors.New("帯域幅は元に戻りました。PCの復元記録を削除できませんでした。")
	}
	return nil
}

func widthName(width string) string {
	if width == "auto" {
		return "20/40 MHz（自動）"
	}
	return width + " MHz"
}

func (a *application) runTuning(ctx context.Context, browser *routerBrowser, baseline routerSnapshot, place string) {
	message, err := a.evaluateTuning(ctx, browser, baseline, place)
	if err != nil {
		if ctx.Err() != nil {
			message = "自動チューニングを中断しました。"
		} else {
			message = err.Error()
		}
		if _, recoveryErr := os.Stat(a.recoveryPath()); recoveryErr == nil {
			a.setTuningStatus("restoring", "元の帯域幅に戻しています…", true)
			if restoreErr := a.restoreTuning(browser); restoreErr != nil {
				message += " " + restoreErr.Error()
			} else {
				message += " 元の帯域幅に戻しました。"
			}
		}
	}

	a.adb.mu.Lock()
	a.adb.tuning = false
	a.adb.mu.Unlock()
	a.tuner.mu.Lock()
	defer a.tuner.mu.Unlock()
	a.tuner.cancel()
	a.tuner.cancel = nil
	a.tuner.status.Busy = false
	a.tuner.status.Message = message
	a.tuner.status.Phase = "done"
	if err != nil {
		a.tuner.status.Phase = "error"
	}
}

type measuredWidth struct {
	width string
	rows  []measurement
}

func (a *application) evaluateTuning(ctx context.Context, browser *routerBrowser, baseline routerSnapshot, place string) (string, error) {
	state, err := browser.read(ctx, "read")
	if err != nil || state.Width != baseline.Width || state.Channel != baseline.Channel || !slices.Equal(state.Options, baseline.Options) {
		return "", errors.New("準備時の設定を確認できません。設定画面を開き直してください。")
	}
	adb, err := identifyADB(ctx)
	if err != nil {
		return "", err
	}
	link, err := pixelLink(ctx, adb)
	if err != nil {
		return "", err
	}
	if link.band != "2.4 GHz" {
		return "", fmt.Errorf("Pixelは%sに接続しています。2.4GHzに接続してからやり直してください。", link.band)
	}
	current := baseline
	measure := func(width, stage string) ([]measurement, error) {
		a.setTuningStatus("running", widthName(width)+"でPixelのWi-Fiを3回測定しています…", true)
		settings := adbRequest{Place: place, Band: "2.4 GHz", Channel: baseline.Channel, Width: width, Stage: stage}
		job, err := a.reserveADB(settings, true)
		if err != nil {
			return nil, err
		}
		return a.runADBMeasurement(ctx, job, link)
	}
	apply := func(width string) error {
		a.setTuningStatus("running", widthName(width)+"の保存とPixelの再接続を確認しています…", true)
		if err := browser.apply(ctx, current, width); err != nil {
			return err
		}
		current.Width = width
		for attempt := 0; attempt < 12; attempt++ {
			if err := waitContext(ctx, 2*time.Second); err != nil {
				return err
			}
			if connected, err := pixelLink(ctx, adb); err == nil && sameRadio(link, connected) {
				return nil
			}
		}
		return errors.New("設定変更後、Pixelが基準と同じ帯域・チャネルに再接続できませんでした。")
	}

	rows, err := measure(baseline.Width, "before")
	if err != nil {
		return "", err
	}
	if err := a.saveTuningRecovery(baseline); err != nil {
		return "", errors.New("元の帯域幅をPCに記録できませんでした。")
	}
	candidates := []measuredWidth{{width: baseline.Width, rows: rows}}
	for _, width := range baseline.Options {
		if width == baseline.Width || slices.ContainsFunc(candidates, func(sample measuredWidth) bool { return sample.width == width }) {
			continue
		}
		if err := apply(width); err != nil {
			return "", err
		}
		results, err := measure(width, "after")
		if err != nil {
			return "", err
		}
		candidates = append(candidates, measuredWidth{width: width, rows: results})
	}

	best := rankWidths(candidates)
	if best == baseline.Width {
		if err := a.restoreTuning(browser); err != nil {
			return "", err
		}
		return fmt.Sprintf("改善がはっきりしなかったため、元の%sを採用しました。", widthName(best)), nil
	}
	if err := apply(best); err != nil {
		return "", err
	}
	verified, err := measure(best, "after")
	if err != nil {
		return "", err
	}
	if rankWidths([]measuredWidth{candidates[0], {width: best, rows: verified}}) != best {
		if err := a.restoreTuning(browser); err != nil {
			return "", err
		}
		return "最後の測定で改善を再確認できなかったため、元の帯域幅に戻しました。", nil
	}
	if err := os.Remove(a.recoveryPath()); err != nil {
		return "", errors.New("PCの復元記録を削除できませんでした。")
	}
	return fmt.Sprintf("%sを適用し、再測定でも改善を確認しました。", widthName(best)), nil
}

func rankWidths(candidates []measuredWidth) string {
	type speedSummary struct{ down, up, latency, replies float64 }
	summaries := make([]speedSummary, len(candidates))
	bestDown, bestUp, bestLatency := 0.0, 0.0, math.Inf(1)
	for i, candidate := range candidates {
		var down, up, latency []float64
		replies := 0
		for _, row := range candidate.rows {
			down, up, latency = append(down, row.Down), append(up, row.Up), append(latency, row.LatencyP95)
			replies += row.Replies
		}
		summary := speedSummary{median(down), median(up), math.Max(2, median(latency)), float64(replies) / float64(9*len(candidate.rows))}
		summaries[i] = summary
		bestDown, bestUp, bestLatency = math.Max(bestDown, summary.down), math.Max(bestUp, summary.up), math.Min(bestLatency, summary.latency)
	}
	top, runnerUp, width := 0.0, 0.0, candidates[0].width
	for i, sample := range summaries {
		quality := .5*(.7*sample.down/bestDown+.3*sample.up/bestUp) + .3*bestLatency/sample.latency + .2*sample.replies
		if quality > top {
			top, runnerUp, width = quality, top, candidates[i].width
		} else {
			runnerUp = math.Max(runnerUp, quality)
		}
	}
	if top-runnerUp < .05 {
		return candidates[0].width
	}
	return width
}
