package main

import (
	"context"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type networkInfo struct {
	IP      string `json:"ip"`
	Gateway string `json:"gateway"`
	Adapter string `json:"adapter"`
	Link    string `json:"link"`
	Wired   bool   `json:"wired"`
}

type probe struct {
	State   string  `json:"state"`
	Latency float64 `json:"latency"`
	Replies int     `json:"replies"`
}

type diagnosis struct {
	Time    time.Time `json:"time"`
	Gateway probe     `json:"gateway"`
	IPv4    probe     `json:"ipv4"`
	IPv6    probe     `json:"ipv6"`
}

func diagnoseNetwork(parent context.Context, netInfo networkInfo) diagnosis {
	ctx, cancel := context.WithTimeout(parent, 9*time.Second)
	defer cancel()
	gateway := make(chan probe, 1)
	v4 := make(chan probe, 1)
	v6 := make(chan probe, 1)
	go func() { gateway <- pingGateway(ctx, netInfo.Gateway) }()
	go func() { v4 <- probeInternet(ctx, "tcp4") }()
	go func() { v6 <- probeInternet(ctx, "tcp6") }()
	return diagnosis{Gateway: <-gateway, IPv4: <-v4, IPv6: <-v6, Time: time.Now().UTC()}
}

func probeInternet(ctx context.Context, family string) probe {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: 5 * time.Second,
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, family, address)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.cloudflare.com/cdn-cgi/trace", nil)
	if err != nil {
		return probe{State: "unavailable"}
	}
	// HTTPS status alone is sufficient. The response body can contain the public IP.
	response, err := client.Do(request)
	if err != nil {
		return probe{State: "unreachable"}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return probe{State: "unreachable"}
	}
	return probe{State: "ok"}
}

var (
	pingTime = regexp.MustCompile(`(?i)([=<])[[:space:]]*([0-9]+(?:[.,][0-9]+)?)[[:space:]]*ms`)
	pingTTL  = regexp.MustCompile(`(?i)\bttl=`)
)

func pingGateway(ctx context.Context, address string) probe {
	ip := net.ParseIP(address)
	if ip == nil || ip.To4() == nil || ip.IsUnspecified() {
		return probe{State: "unavailable"}
	}
	command := pingCommand(ctx, ip.String())
	if command == nil {
		return probe{State: "unavailable"}
	}
	output, err := command.Output()
	var values []float64
	for _, line := range strings.Split(string(output), "\n") {
		if !pingTTL.MatchString(line) {
			continue
		}
		match := pingTime.FindStringSubmatch(line)
		if len(match) != 3 {
			continue
		}
		value, err := strconv.ParseFloat(strings.ReplaceAll(match[2], ",", "."), 64)
		if err != nil {
			continue
		}
		if match[1] == "<" {
			value /= 2
		}
		values = append(values, value)
	}
	if len(values) > 0 {
		return probe{State: "ok", Latency: median(values), Replies: len(values)}
	}
	if _, exists := err.(*exec.ExitError); exists || err == nil {
		return probe{State: "unreachable"}
	}
	return probe{State: "unavailable"}
}

func exampleDiagnosis() diagnosis {
	return diagnosis{Time: time.Now(), Gateway: probe{State: "ok", Latency: 0.7, Replies: 5},
		IPv4: probe{State: "ok"}, IPv6: probe{State: "ok"}}
}
