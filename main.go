package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
)

//go:embed web
var webFiles embed.FS

const (
	downloadSize = 4 * 1024 * 1024
	uploadSize   = 2 * 1024 * 1024
)

type application struct {
	demo     bool
	network  networkInfo
	admin    string
	device   string
	code     string
	download []byte
	history  *measurementHistory
	web      fs.FS
	diagnose chan struct{}
	transfer chan struct{}
	qr       []byte
	release  string
	adb      adbMeasurement
	tuner    tuningController
}

type profile struct {
	Demo         bool        `json:"demo"`
	Network      networkInfo `json:"network"`
	DeviceURL    string      `json:"deviceURL"`
	PairURL      string      `json:"pairURL"`
	Code         string      `json:"code"`
	HistoryError bool        `json:"historyError"`
	DownloadURL  string      `json:"downloadURL,omitempty"`
	AutoTune     bool        `json:"autoTune"`
}

const releaseURL = "/download/Wi-Fi-Tuner-Windows-x64.zip"

func main() {
	port := flag.Int("port", 17843, "HTTP port")
	demo := flag.Bool("demo", false, "serve an isolated sample interface")
	noBrowser := flag.Bool("no-browser", false, "do not open the local browser")
	release := flag.String("demo-download", "", "serve this release ZIP in demo mode")
	flag.Parse()
	if err := run(*port, *demo, *noBrowser, *release); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if stat, statErr := os.Stdin.Stat(); runtime.GOOS == "windows" && statErr == nil && stat.Mode()&os.ModeCharDevice != 0 {
			fmt.Println("Press Enter to close.")
			_, _ = fmt.Scanln()
		}
		os.Exit(1)
	}
}

func run(port int, demo, noBrowser bool, release string) error {
	if port < 1 || port > 65535 {
		return errors.New("invalid port")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	bindHost := "127.0.0.1"
	var info networkInfo
	if demo {
		if release != "" {
			info, err := os.Stat(release)
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("release ZIP is unavailable: %s", release)
			}
		}
		bindHost = "0.0.0.0"
		info = networkInfo{IP: "192.168.0.100", Gateway: "192.168.0.1", Adapter: "イーサネット", Link: "1 Gbps", Wired: true}
	} else {
		release = ""
		info = detectNetwork(ctx)
	}

	adminHost := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	adminListener, err := net.Listen("tcp4", net.JoinHostPort(bindHost, strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("cannot start Wi-Fi Tuner on port %d: %w", port, err)
	}
	defer adminListener.Close()

	history, err := openHistory(demo)
	if err != nil {
		return err
	}
	code, err := pairingCode()
	if err != nil {
		return err
	}
	files, err := fs.Sub(webFiles, "web")
	if err != nil {
		return err
	}
	app := &application{demo: demo, network: info, admin: adminHost, code: code, history: history, web: files, diagnose: make(chan struct{}, 1), transfer: make(chan struct{}, 2), release: release}
	if !demo {
		app.download = make([]byte, downloadSize)
		if _, err := rand.Read(app.download); err != nil {
			return err
		}
		if ip := net.ParseIP(info.IP); ip != nil && ip.To4() != nil && ip.IsPrivate() {
			deviceHost := net.JoinHostPort(info.IP, strconv.Itoa(port))
			listener, err := net.Listen("tcp4", deviceHost)
			if err == nil {
				defer listener.Close()
				app.device = deviceHost
				app.qr, err = qrcode.Encode(app.pairURL(), qrcode.Medium, 256)
				if err != nil {
					return err
				}
				go func() {
					if err := server(app.routes(false)).Serve(listener); err != nil && !errors.Is(err, net.ErrClosed) {
						log.Print(err)
					}
				}()
			} else {
				log.Printf("LAN endpoint unavailable: %v", err)
			}
		}
	}
	fmt.Printf("Wi-Fi Tuner\nPC dashboard: http://%s/\n", adminHost)
	if app.device != "" {
		fmt.Printf("Device page: http://%s/device\n", app.device)
	}
	fmt.Println("Keep this window open during measurements. Close it to stop.")
	if !demo && !noBrowser {
		openBrowser("http://" + adminHost + "/")
	}
	return server(app.routes(true)).Serve(adminListener)
}

func server(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 22 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 8192}
}

func pairingCode() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var random [10]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	for i, value := range random {
		random[i] = alphabet[value&31]
	}
	return string(random[:]), nil
}

func (a *application) pairURL() string {
	if a.demo {
		return "/device#DEMO"
	}
	if a.device == "" {
		return ""
	}
	return "http://" + a.device + "/device#" + a.code
}

func (a *application) routes(admin bool) http.Handler {
	router := http.NewServeMux()
	addPage := func(path, file, contentType string) {
		data, err := fs.ReadFile(a.web, file)
		if err != nil {
			panic(err)
		}
		router.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", contentType)
			_, _ = w.Write(data)
		})
	}
	addPage("/assets/app.css", "app.css", "text/css; charset=utf-8")
	addPage("/assets/common.js", "common.js", "text/javascript; charset=utf-8")
	if admin {
		addPage("/{$}", "index.html", "text/html; charset=utf-8")
		addPage("/assets/dashboard.js", "dashboard.js", "text/javascript; charset=utf-8")
		addPage("/assets/recommendation.js", "recommendation.js", "text/javascript; charset=utf-8")
		addPage("/assets/auto-tune.js", "auto-tune.js", "text/javascript; charset=utf-8")
		router.HandleFunc("GET /api/profile", a.getProfile)
		router.HandleFunc("GET /api/history", a.getHistory)
		router.HandleFunc("GET /api/history.csv", a.exportHistory)
		router.HandleFunc("GET /api/qr", a.getQR)
		router.HandleFunc("POST /api/diagnose", a.runDiagnosis)
		if !a.demo {
			router.HandleFunc("GET /api/adb", a.getADBStatus)
			router.HandleFunc("POST /api/adb", a.startADBMeasurement)
			router.HandleFunc("GET /api/tuning", a.getTuningStatus)
			router.HandleFunc("POST /api/tuning/{action}", a.controlTuning)
		}
	}
	if a.demo && a.release != "" {
		router.HandleFunc("GET "+releaseURL, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="Wi-Fi-Tuner-Windows-x64.zip"`)
			http.ServeFile(w, r, a.release)
		})
	}
	if !admin || a.demo {
		addPage("/device", "device.html", "text/html; charset=utf-8")
		addPage("/assets/device.js", "device.js", "text/javascript; charset=utf-8")
		router.HandleFunc("GET /api/device-mode", func(w http.ResponseWriter, r *http.Request) {
			sendJSON(w, map[string]bool{"demo": a.demo})
		})
	}
	if !admin {
		router.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/device", http.StatusFound)
		})
		router.HandleFunc("GET /api/device/session", a.requireCode(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		router.HandleFunc("GET /api/device/latency", a.requireCode(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		router.HandleFunc("GET /api/device/download", a.requireCode(a.limitTransfer(a.sendDownload)))
		router.HandleFunc("POST /api/device/upload", a.requireCode(a.limitTransfer(a.receiveUpload)))
		router.HandleFunc("POST /api/device/result", a.requireCode(a.saveResult))
		router.HandleFunc("GET /api/device/adb/{id}", a.requireCode(a.getADBJob))
		router.HandleFunc("POST /api/device/adb/{id}", a.requireCode(a.saveADBJob))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'")
		if !a.demo {
			expectedHost := a.device
			if admin {
				expectedHost = a.admin
			}
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			ip := net.ParseIP(host)
			if !strings.EqualFold(r.Host, expectedHost) || ip == nil ||
				(admin && !ip.IsLoopback()) || (!admin && !ip.IsPrivate()) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
		}
		router.ServeHTTP(w, r)
	})
}

func (a *application) requireCode(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-WiFi-Code")), []byte(a.code)) != 1 {
			http.Error(w, "Invalid pairing code", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (a *application) limitTransfer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case a.transfer <- struct{}{}:
			defer func() { <-a.transfer }()
		default:
			http.Error(w, "Measurement busy", http.StatusTooManyRequests)
			return
		}
		next(w, r)
	}
}

func sendJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(value)
}

func (a *application) getProfile(w http.ResponseWriter, r *http.Request) {
	var deviceURL, code string
	if a.demo {
		deviceURL = "/device"
		code = "DEMO"
	} else if a.device != "" {
		deviceURL = "http://" + a.device + "/device"
		code = a.code
	}
	value := profile{Demo: a.demo, Network: a.network, DeviceURL: deviceURL, PairURL: a.pairURL(), Code: code, HistoryError: a.history.readError, AutoTune: a.tuningAvailable()}
	if a.demo && a.release != "" {
		value.DownloadURL = releaseURL
	}
	sendJSON(w, value)
}

func (a *application) getQR(w http.ResponseWriter, r *http.Request) {
	if len(a.qr) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(a.qr)
}

func (a *application) getHistory(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, a.history.list())
}

func (a *application) exportHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="wifi-measurements.csv"`)
	_, _ = io.WriteString(w, "\ufeff")
	csvWriter := csv.NewWriter(w)
	csvWriter.UseCRLF = true
	_ = csvWriter.Write([]string{"日時", "端末", "場所", "区分", "帯域", "設定メモ", "下り (Mbps)", "上り (Mbps)", "応答時間の中央値 (ms)", "応答時間の95パーセンタイル (ms)", "応答成功回数", "チャネル", "帯域幅 (MHz)"})
	phases := map[string]string{"before": "変更前", "after": "変更後"}
	for _, row := range a.history.list() {
		_ = csvWriter.Write([]string{row.Time.Format(time.RFC3339), row.Device, csvText(row.Place), phases[row.Stage], row.Band, csvText(row.Note),
			formatMeasurement(row.Down), formatMeasurement(row.Up), formatMeasurement(row.Latency), formatMeasurement(row.LatencyP95), strconv.Itoa(row.Replies), csvSetting(row.Channel), csvSetting(row.Width)})
	}
	csvWriter.Flush()
}

func csvSetting(value string) string {
	if value == "auto" {
		return "自動"
	}
	return value
}

func csvText(value string) string {
	if strings.HasPrefix(value, "=") || strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "@") {
		return "'" + value
	}
	return value
}

func formatMeasurement(value float64) string {
	return strconv.FormatFloat(value, 'f', 1, 64)
}

func (a *application) runDiagnosis(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-WiFi-Console") != "1" {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if a.demo {
		sendJSON(w, exampleDiagnosis())
		return
	}
	select {
	case a.diagnose <- struct{}{}:
		defer func() { <-a.diagnose }()
	default:
		http.Error(w, "Diagnosis already running", http.StatusTooManyRequests)
		return
	}
	result := diagnoseNetwork(r.Context(), a.network)
	sendJSON(w, result)
}

func (a *application) sendDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(a.download)))
	_, _ = w.Write(a.download)
}

func (a *application) receiveUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, uploadSize)
	n, err := io.Copy(io.Discard, r.Body)
	if err != nil || n != uploadSize {
		http.Error(w, "Invalid transfer size", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *application) saveResult(w http.ResponseWriter, r *http.Request) {
	var row measurement
	reader := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	reader.DisallowUnknownFields()
	if err := reader.Decode(&row); err != nil || reader.Decode(new(any)) != io.EOF || !row.validate() {
		http.Error(w, "Invalid measurement", http.StatusBadRequest)
		return
	}
	row.Time = time.Now().UTC()
	saved, err := a.history.append(row)
	if err != nil {
		log.Printf("Could not save result: %v", err)
		http.Error(w, "Unable to save measurement", http.StatusInternalServerError)
		return
	}
	sendJSON(w, saved)
}
