package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func systemPath(name string) string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", name)
}

func hiddenCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, systemPath(name), args...)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return command
}

func detectNetwork(ctx context.Context) networkInfo {
	const script = `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$routes = foreach ($route in (Get-NetRoute -AddressFamily IPv4 -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue)) {
  $index = $route.InterfaceIndex
  $net = Get-NetIPInterface -InterfaceIndex $index -AddressFamily IPv4 -ErrorAction SilentlyContinue
  if (!$net -or $net.ConnectionState -ne 'Connected' -or $route.NextHop -eq '0.0.0.0') { continue }
  $addr = Get-NetIPAddress -InterfaceIndex $index -AddressFamily IPv4 -AddressState Preferred -ErrorAction SilentlyContinue |
    Where-Object { !$_.SkipAsSource -and $_.IPAddress -notlike '169.254.*' } | Select-Object -First 1
  if (!$addr) { continue }
  $adapter = Get-NetAdapter -InterfaceIndex $index -ErrorAction SilentlyContinue
  [pscustomobject]@{
    metric = [int]$route.RouteMetric + [int]$net.InterfaceMetric
    ip = $addr.IPAddress
    gateway = $route.NextHop
    adapter = $net.InterfaceAlias
    link = [string]$adapter.LinkSpeed
    wired = [bool]($adapter -and $adapter.HardwareInterface -and ($adapter.ifType -eq 6 -or $adapter.InterfaceType -eq 6))
  }
}
if ($routes) {
  $routes | Sort-Object -Property @{Expression='wired';Descending=$true}, metric | Select-Object -First 1 | ConvertTo-Json -Compress
} else {
  foreach ($adapter in (Get-NetAdapter -Physical | Where-Object { $_.Status -eq 'Up' })) {
    $addr = Get-NetIPAddress -InterfaceIndex $adapter.ifIndex -AddressFamily IPv4 -AddressState Preferred -ErrorAction SilentlyContinue |
      Where-Object { !$_.SkipAsSource -and $_.IPAddress -notlike '169.254.*' } | Select-Object -First 1
    if (!$addr) { continue }
    [pscustomobject]@{
      ip = $addr.IPAddress
      adapter = $adapter.Name
      link = [string]$adapter.LinkSpeed
      wired = [bool]($adapter.ifType -eq 6 -or $adapter.InterfaceType -eq 6)
    } | ConvertTo-Json -Compress
    break
  }
}
`
	command := hiddenCommand(ctx, `WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command", script)
	output, err := command.Output()
	var info networkInfo
	if err == nil {
		_ = json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(string(output)), "\ufeff")), &info)
	}
	return info
}

func pingCommand(ctx context.Context, address string) *exec.Cmd {
	return hiddenCommand(ctx, "ping.exe", "-4", "-n", "5", "-w", "750", address)
}

func openBrowser(url string) {
	command := hiddenCommand(context.Background(), "rundll32.exe", "url.dll,FileProtocolHandler", url)
	if err := command.Start(); err == nil {
		go func() { _ = command.Wait() }()
	}
}
