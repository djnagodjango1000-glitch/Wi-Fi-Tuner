package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const adbTrials = 3

type adbRequest struct {
	Place   string `json:"place"`
	Band    string `json:"band"`
	Channel string `json:"channel"`
	Width   string `json:"width"`
	Stage   string `json:"stage"`
}

type adbStatus struct {
	Phase   string `json:"phase"`
	Message string `json:"message"`
	Band    string `json:"band,omitempty"`
	Channel int    `json:"channel,omitempty"`
}

type adbLink struct {
	ip      string
	band    string
	channel int
	bssid   string
}

type adbJob struct {
	id       string
	settings adbRequest
	status   adbStatus
	link     adbLink
	result   chan []adbMetrics
}

type adbMeasurement struct {
	mu     sync.Mutex
	job    *adbJob
	tuning bool
}

type adbMetrics struct {
	Down       float64 `json:"down"`
	Up         float64 `json:"up"`
	Latency    float64 `json:"latency"`
	LatencyP95 float64 `json:"latencyP95"`
	Replies    int     `json:"replies"`
}

func findADB() (string, error) {
	if executable, err := os.Executable(); err == nil {
		name := "adb"
		if filepath.Ext(executable) == ".exe" {
			name += ".exe"
		}
		path := filepath.Join(filepath.Dir(executable), "platform-tools", name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return exec.LookPath("adb")
}

func adbUSB(ctx context.Context, path string, args ...string) (string, error) {
	commandContext, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(commandContext, path, append([]string{"-d"}, args...)...)
	output, err := cmd.Output()
	return strings.TrimSpace(string(output)), err
}

var (
	adbFrequency = regexp.MustCompile(`(?i)\bfrequency:\s*([0-9]{4})\s*MHz`)
	adbBSSID     = regexp.MustCompile(`(?i)\bBSSID:\s*([0-9a-f]{2}(?::[0-9a-f]{2}){5})`)
	adbIPv4      = regexp.MustCompile(`\binet\s+([0-9.]+)/`)
)

func pixelLink(ctx context.Context, adb string) (adbLink, error) {
	status, err := adbUSB(ctx, adb, "shell", "cmd", "wifi", "status")
	if err != nil || (!strings.Contains(status, "Wifi is connected to") && !strings.Contains(status, "Supplicant state: COMPLETED")) {
		return adbLink{}, errors.New("PixelのWi-Fi接続を確認できません。Pixelを自宅のWi-Fiに接続してください。")
	}
	frequency := adbFrequency.FindStringSubmatch(status)
	bssid := adbBSSID.FindStringSubmatch(status)
	if len(frequency) < 2 || len(bssid) < 2 || bssid[1] == "02:00:00:00:00:00" {
		return adbLink{}, errors.New("Pixelの接続周波数またはアクセスポイントを確認できません。")
	}
	mhz, _ := strconv.Atoi(frequency[1])
	band, channel := frequencyChannel(mhz)
	if band == "" {
		return adbLink{}, errors.New("Pixelを2.4 GHzまたは5 GHzにつないでください。")
	}
	address, err := adbUSB(ctx, adb, "shell", "ip", "-o", "-4", "addr", "show", "dev", "wlan0")
	ip := adbIPv4.FindStringSubmatch(address)
	if err != nil || len(ip) != 2 {
		return adbLink{}, errors.New("PixelのWi-Fi用IPv4アドレスを取得できません。")
	}
	wifiIP := net.ParseIP(ip[1])
	if wifiIP == nil || wifiIP.To4() == nil || !wifiIP.IsPrivate() {
		return adbLink{}, errors.New("PixelのWi-Fi用プライベートIPv4アドレスを確認できません。")
	}
	return adbLink{ip: wifiIP.String(), band: band, channel: channel, bssid: strings.ToLower(bssid[1])}, nil
}

func frequencyChannel(mhz int) (string, int) {
	switch {
	case mhz >= 2412 && mhz <= 2472 && (mhz-2407)%5 == 0:
		return "2.4 GHz", (mhz - 2407) / 5
	case mhz >= 5180 && mhz <= 5720 && (mhz-5000)%5 == 0:
		return "5 GHz", (mhz - 5000) / 5
	default:
		return "", 0
	}
}

func (a *application) getADBStatus(w http.ResponseWriter, r *http.Request) {
	a.adb.mu.Lock()
	status := adbStatus{Phase: "idle", Message: "Pixel 6aをUSBで有線PCに接続すると、スマホの測定をPCから開始できます。"}
	if a.adb.job != nil {
		status = a.adb.job.status
	}
	a.adb.mu.Unlock()
	sendJSON(w, status)
}

func (a *application) startADBMeasurement(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-WiFi-Console") != "1" {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if a.demo || a.device == "" {
		http.Error(w, "LAN measurement unavailable", http.StatusServiceUnavailable)
		return
	}

	var settings adbRequest
	reader := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	reader.DisallowUnknownFields()
	if err := reader.Decode(&settings); err != nil || reader.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid input", http.StatusBadRequest)
		return
	}
	settings.Place = strings.TrimSpace(settings.Place)
	config := measurement{Band: settings.Band, Channel: settings.Channel, Width: settings.Width}
	if !config.validWiFiSettings() || config.Channel == "" || config.Width == "" ||
		settings.Place == "" || !validText(settings.Place, 30) || (settings.Stage != "before" && settings.Stage != "after") {
		http.Error(w, "Invalid input", http.StatusBadRequest)
		return
	}
	job, err := a.reserveADB(settings, false)
	if err != nil {
		http.Error(w, "Measurement already running or unavailable", http.StatusConflict)
		return
	}
	go func() {
		_, _ = a.runADBMeasurement(context.Background(), job, adbLink{})
	}()
	w.WriteHeader(http.StatusAccepted)
}

func (a *application) reserveADB(settings adbRequest, tuning bool) (*adbJob, error) {
	nonce, err := secureID()
	if err != nil {
		return nil, err
	}
	job := &adbJob{
		id: nonce, settings: settings,
		status: adbStatus{Phase: "checking", Message: "USBでPixel 6aを確認中…"},
		result: make(chan []adbMetrics, 1),
	}
	a.adb.mu.Lock()
	defer a.adb.mu.Unlock()
	active := a.adb.job
	if a.adb.tuning != tuning || (active != nil && active.status.Phase != "done" && active.status.Phase != "error") {
		return nil, errors.New("別のUSB測定が動作中です。")
	}
	a.adb.job = job
	return job, nil
}

func secureID() (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(nonce[:]), nil
}

func identifyADB(ctx context.Context) (string, error) {
	adb, err := findADB()
	if err != nil {
		return "", errors.New("ADBが見つかりません。Android SDKのplatform-toolsをWi-Fi Tunerと同じ場所に展開してください。")
	}
	state, err := adbUSB(ctx, adb, "get-state")
	if err != nil || state != "device" {
		return "", errors.New("USB接続の端末を1台にし、PixelでUSBデバッグを許可してください。")
	}
	model, err := adbUSB(ctx, adb, "shell", "getprop", "ro.product.model")
	if err != nil || model != "Pixel 6a" {
		return "", errors.New("USBで接続された端末をPixel 6aとして確認できません。")
	}
	return adb, nil
}

func (a *application) runADBMeasurement(parent context.Context, job *adbJob, expected adbLink) ([]measurement, error) {
	ctx, cancel := context.WithTimeout(parent, 180*time.Second)
	defer cancel()
	setPhase := func(phase, message string) {
		a.adb.mu.Lock()
		job.status = adbStatus{Phase: phase, Message: message, Band: job.link.band, Channel: job.link.channel}
		a.adb.mu.Unlock()
	}
	fail := func(message string) ([]measurement, error) {
		setPhase("error", message)
		return nil, errors.New(message)
	}

	adb, err := identifyADB(ctx)
	if err != nil {
		return fail(err.Error())
	}
	link, err := pixelLink(ctx, adb)
	if err != nil {
		return fail(err.Error())
	}
	if expected.bssid != "" && !sameRadio(expected, link) {
		return fail("Pixelが基準測定と同じ帯域・チャネルに接続していません。")
	}

	a.adb.mu.Lock()
	job.link = link
	a.adb.mu.Unlock()
	if link.band != job.settings.Band {
		return fail(fmt.Sprintf("Pixelは%sに接続中です。比較する帯域を選び直してください。", link.band))
	}
	if job.settings.Channel != "auto" && job.settings.Channel != strconv.Itoa(link.channel) {
		return fail(fmt.Sprintf("Pixelの接続は%d chです。測定条件とルーターの設定を確認してください。", link.channel))
	}
	setPhase("measuring", "Pixelで測定中… 測定ページを開いたままにしてください。")
	url := "http://" + a.device + "/device?adb=" + job.id + "#" + a.code
	output, err := adbUSB(ctx, adb, "shell", "am", "start", "-W", "-a", "android.intent.action.VIEW", "-c", "android.intent.category.BROWSABLE", "-d", url)
	if err != nil || !strings.Contains(output, "Status: ok") {
		return fail("Pixelでブラウザを開けません。Pixelのロックを解除し、既定のブラウザを選んでください。")
	}

	var results []adbMetrics
	select {
	case results = <-job.result:
	case <-ctx.Done():
		return fail("測定が時間内に終わりませんでした。Pixelのブラウザで測定画面が開くか確認してください。")
	}
	if len(results) != adbTrials {
		return fail("Pixelで測定が中断されました。Wi-Fiを確認し、測定ページを開いたまま再試行してください。")
	}
	setPhase("checking", "測定後のWi-Fi接続を確認中…")
	finalLink, err := pixelLink(ctx, adb)
	if err != nil || finalLink != link {
		return fail("測定中にPixelのWi-Fi接続が変わりました。同じ帯域・チャネルで測り直してください。")
	}

	timestamp := time.Now().UTC()
	records := make([]measurement, 0, len(results))
	for _, result := range results {
		id, err := secureID()
		if err != nil {
			return fail("測定結果を準備できませんでした。")
		}
		record := job.measurement(result)
		record.ID = id
		record.Time = timestamp
		if _, err := a.history.append(record); err != nil {
			return fail("測定履歴への保存でエラーが発生しました。保存できた分は「測定履歴」で確認できます。")
		}
		records = append(records, record)
	}
	setPhase("done", "3回分を保存しました。「おすすめ設定」で同じ端末・場所の候補を比較できます。")
	return records, nil
}

func sameRadio(a, b adbLink) bool {
	return a.bssid != "" && a.bssid == b.bssid && a.band == b.band && a.channel == b.channel
}

func (j *adbJob) measurement(result adbMetrics) measurement {
	return measurement{
		Device: "Pixel 6a", Place: j.settings.Place, Band: j.settings.Band, Channel: j.settings.Channel,
		Width: j.settings.Width, Stage: j.settings.Stage, Note: fmt.Sprintf("ADB測定 · 実測時 %d ch", j.link.channel),
		Down: result.Down, Up: result.Up, Latency: result.Latency, LatencyP95: result.LatencyP95, Replies: result.Replies,
	}
}

// Called with the ADB state locked; authorization also binds the job to the Wi-Fi IP reported over USB.
func (a *application) measurementJob(r *http.Request) *adbJob {
	job := a.adb.job
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if job == nil || job.status.Phase != "measuring" || job.id != r.PathValue("id") || job.link.ip != ip {
		return nil
	}
	return job
}

func (a *application) getADBJob(w http.ResponseWriter, r *http.Request) {
	a.adb.mu.Lock()
	defer a.adb.mu.Unlock()
	job := a.measurementJob(r)
	if job == nil {
		http.NotFound(w, r)
		return
	}
	sendJSON(w, job.settings)
}

func (a *application) saveADBJob(w http.ResponseWriter, r *http.Request) {
	var results []adbMetrics
	reader := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	reader.DisallowUnknownFields()
	if err := reader.Decode(&results); err != nil || reader.Decode(new(any)) != io.EOF || (len(results) != 0 && len(results) != adbTrials) {
		http.Error(w, "Invalid ADB results", http.StatusBadRequest)
		return
	}
	a.adb.mu.Lock()
	defer a.adb.mu.Unlock()
	job := a.measurementJob(r)
	if job == nil {
		http.NotFound(w, r)
		return
	}
	for _, result := range results {
		record := job.measurement(result)
		record.ID = job.id
		if !record.validate() {
			http.Error(w, "Invalid ADB results", http.StatusBadRequest)
			return
		}
	}
	select {
	case job.result <- results:
		job.status = adbStatus{Phase: "checking", Message: "測定後のWi-Fi接続を確認中…", Band: job.link.band, Channel: job.link.channel}
	default:
		http.Error(w, "ADB results already received", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
