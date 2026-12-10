package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type measurement struct {
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Device     string    `json:"device"`
	Place      string    `json:"place"`
	Band       string    `json:"band"`
	Stage      string    `json:"stage"`
	Note       string    `json:"note"`
	Down       float64   `json:"down"`
	Up         float64   `json:"up"`
	Latency    float64   `json:"latency"`
	LatencyP95 float64   `json:"latencyP95"`
	Replies    int       `json:"replies"`
}

func (m *measurement) validate() bool {
	m.Place = strings.TrimSpace(m.Place)
	m.Note = strings.TrimSpace(m.Note)
	return len(m.ID) == 32 && strings.Trim(m.ID, "0123456789abcdef") == "" &&
		slices.Contains([]string{"Pixel 6a", "Fire HD 10", "その他"}, m.Device) &&
		slices.Contains([]string{"2.4 GHz", "5 GHz", "不明"}, m.Band) &&
		(m.Stage == "before" || m.Stage == "after") &&
		m.Place != "" && validText(m.Place, 30) && validText(m.Note, 100) &&
		m.Down > 0 && m.Down <= 100000 && m.Up > 0 && m.Up <= 100000 &&
		m.Latency >= 0 && m.LatencyP95 >= m.Latency && m.LatencyP95 <= 5000 &&
		m.Replies >= 1 && m.Replies <= 9
}

func validText(value string, max int) bool {
	return utf8.RuneCountInString(value) <= max && !strings.ContainsFunc(value, unicode.IsControl)
}

type measurementHistory struct {
	mu        sync.Mutex
	rows      []measurement
	path      string
	readError bool
}

func openHistory(demo bool) (*measurementHistory, error) {
	if demo {
		return &measurementHistory{rows: exampleHistory()}, nil
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("cannot locate user data folder: %w", err)
	}
	return loadHistory(filepath.Join(config, "WiFiTuner", "measurements.jsonl")), nil
}

func loadHistory(path string) *measurementHistory {
	h := &measurementHistory{rows: []measurement{}, path: path}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return h
	}
	if err != nil {
		h.readError = true
		return h
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	seen := make(map[string]bool)
	for scanner.Scan() {
		var row measurement
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil || !row.validate() || row.Time.IsZero() {
			h.readError = true
		} else if !seen[row.ID] {
			h.rows = append(h.rows, row)
			seen[row.ID] = true
		}
	}
	h.readError = h.readError || scanner.Err() != nil
	slices.Reverse(h.rows)
	return h
}

func (h *measurementHistory) list() []measurement {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]measurement{}, h.rows...)
}

func (h *measurementHistory) append(row measurement) (measurement, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for _, existing := range h.rows {
		if row.ID == existing.ID {
			return existing, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0700); err != nil {
		return measurement{}, err
	}
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return measurement{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return measurement{}, err
	}

	// A previous process interruption may have left an incomplete final record.
	// Start a fresh line without modifying the earlier records.
	encoded, err := json.Marshal(row)
	if err != nil {
		return measurement{}, err
	}
	if end := info.Size(); end > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], end-1); err != nil {
			return measurement{}, err
		}
		if last[0] != '\n' {
			encoded = append([]byte{'\n'}, encoded...)
		}
	}
	if _, err := f.Write(append(encoded, '\n')); err != nil {
		return measurement{}, err
	}
	if err := f.Sync(); err != nil {
		return measurement{}, err
	}
	h.rows = append([]measurement{row}, h.rows...)
	return row, nil
}

func exampleHistory() []measurement {
	now := time.Now().Truncate(time.Minute)
	return []measurement{
		{ID: "00000000000000000000000000000003", Time: now, Device: "Pixel 6a", Place: "リビング", Band: "5 GHz", Stage: "after", Note: "5 GHzをW52（36ch）、80 MHzに変更", Down: 422.8, Up: 267.4, Latency: 4.2, LatencyP95: 7.8, Replies: 9},
		{ID: "00000000000000000000000000000002", Time: now.Add(-15 * time.Minute), Device: "Fire HD 10", Place: "寝室", Band: "2.4 GHz", Stage: "before", Note: "チャネル自動、20 MHz", Down: 82.6, Up: 62.4, Latency: 9.1, LatencyP95: 20.5, Replies: 9},
		{ID: "00000000000000000000000000000001", Time: now.Add(-30 * time.Minute), Device: "Pixel 6a", Place: "リビング", Band: "5 GHz", Stage: "before", Note: "チャネル自動、80 MHz", Down: 318.5, Up: 218.9, Latency: 7.1, LatencyP95: 15.2, Replies: 9},
	}
}

func median(values []float64) float64 {
	slices.Sort(values)
	middle := len(values) / 2
	if len(values)%2 == 0 {
		return math.Round((values[middle-1]+values[middle])*5) / 10
	}
	return values[middle]
}
