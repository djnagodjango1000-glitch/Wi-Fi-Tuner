//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"net"
	"os/exec"
)

func detectNetwork(ctx context.Context) networkInfo {
	var routes []struct {
		Gateway string `json:"gateway"`
		Device  string `json:"dev"`
		Source  string `json:"prefsrc"`
	}
	output, err := exec.CommandContext(ctx, "ip", "-4", "-j", "route", "get", "1.1.1.1").Output()
	if err == nil && json.Unmarshal(output, &routes) == nil && len(routes) > 0 {
		route := routes[0]
		return networkInfo{IP: route.Source, Gateway: route.Gateway, Adapter: route.Device}
	}
	interfaces, _ := net.InterfaceAddrs()
	for _, address := range interfaces {
		ip, _, err := net.ParseCIDR(address.String())
		if err == nil && ip.To4() != nil && ip.IsPrivate() {
			return networkInfo{IP: ip.String()}
		}
	}
	return networkInfo{}
}

func pingCommand(ctx context.Context, address string) *exec.Cmd {
	return exec.CommandContext(ctx, "ping", "-4", "-n", "-c", "5", "-W", "1", address)
}

func openBrowser(url string) {
	command := exec.Command("xdg-open", url)
	if err := command.Start(); err == nil {
		go func() { _ = command.Wait() }()
	}
}
