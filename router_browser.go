package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

// The router driver operates the visible management screen after the owner signs in.
type routerSnapshot struct {
	Width   string   `json:"width"`
	Channel string   `json:"channel"`
	Options []string `json:"options"`
	Error   string   `json:"error"`
	Model   bool     `json:"model"`
}

type routerBrowser struct {
	ctx    context.Context
	cancel context.CancelFunc
	host   string
	script string
	model  bool
}

func browserExecutable() string {
	if runtime.GOOS == "windows" {
		folders := []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")}
		for _, executable := range []string{
			filepath.Join("Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join("Google", "Chrome", "Application", "chrome.exe"),
		} {
			for _, folder := range folders {
				if folder == "" {
					continue
				}
				path := filepath.Join(folder, executable)
				if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
					return path
				}
			}
		}
	}
	for _, name := range []string{"msedge", "google-chrome", "chromium"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

func openRouterBrowser(host, script string) (*routerBrowser, error) {
	path := browserExecutable()
	if path == "" {
		return nil, errors.New("EdgeまたはChromeを確認できません。Windowsにブラウザをインストールしてください。")
	}
	allocator, stopAllocator := chromedp.NewExecAllocator(context.Background(),
		chromedp.ExecPath(path), chromedp.NoFirstRun, chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("remote-debugging-address", "127.0.0.1"), chromedp.Flag("disable-extensions", true))
	ctx, stopTab := chromedp.NewContext(allocator)
	cancel := func() { stopTab(); stopAllocator() }
	watchdog := time.AfterFunc(30*time.Second, stopAllocator)
	err := chromedp.Run(ctx, chromedp.Navigate("http://"+host+"/"))
	watchdog.Stop()
	if err != nil {
		cancel()
		return nil, errors.New("有線PCの既定ゲートウェイで管理画面を開けませんでした。")
	}
	browser := &routerBrowser{ctx: ctx, cancel: cancel, host: host, script: script}
	for range 16 {
		if state, err := browser.evaluate(context.Background(), "model", "", ""); err == nil && state.Model {
			browser.model = true
			break
		}
		if err := waitContext(ctx, 375*time.Millisecond); err != nil {
			break
		}
	}
	return browser, nil
}

func (b *routerBrowser) evaluate(parent context.Context, action, value, channel string) (routerSnapshot, error) {
	ctx, cancel := context.WithTimeout(b.ctx, 6*time.Second)
	defer cancel()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	if err := parent.Err(); err != nil {
		return routerSnapshot{}, err
	}
	arguments, err := json.Marshal([]string{action, b.host, value, channel})
	if err != nil {
		return routerSnapshot{}, err
	}
	var state routerSnapshot
	expression := strings.TrimSpace(b.script) + "(..." + string(arguments) + ")"
	if err := chromedp.Run(ctx, chromedp.Evaluate(expression, &state)); err != nil {
		return routerSnapshot{}, errors.New("管理用ブラウザとの接続を確認できません。管理画面を開いた状態で再試行してください。")
	}
	return state, nil
}

func (b *routerBrowser) read(ctx context.Context, action string) (routerSnapshot, error) {
	snapshot, err := b.evaluate(ctx, action, "", "")
	if err == nil && snapshot.Error != "" {
		err = errors.New("日本語の「詳細設定 → ワイヤレス → ワイヤレス設定」で2.4GHzチャンネル幅と保存ボタンを確認してください。")
	}
	if err == nil && !b.model && !snapshot.Model {
		err = errors.New("管理用ブラウザでArcher AX23V v1.0を確認できません。ログイン画面から開き直してください。")
	}
	return snapshot, err
}

func (b *routerBrowser) apply(ctx context.Context, expected routerSnapshot, width string) error {
	state, err := b.read(ctx, "read")
	if err != nil {
		return err
	}
	if state.Channel != expected.Channel || state.Width != expected.Width || !slices.Contains(state.Options, width) {
		return errors.New("管理画面の設定が準備時と異なります。")
	}
	if width == state.Width {
		return nil
	}
	state, err = b.evaluate(ctx, "select", width, expected.Channel)
	if err != nil || state.Error != "" || state.Width != width {
		return errors.New("2.4GHzチャンネル幅を選択できませんでした。")
	}
	state, err = b.evaluate(ctx, "save", width, expected.Channel)
	if err != nil || state.Error != "" {
		return errors.New("2.4GHzチャンネル幅の保存を確認できませんでした。")
	}
	if err := waitContext(ctx, 3*time.Second); err != nil {
		return err
	}
	saved, err := b.reload(ctx)
	if err != nil || saved.Width != width || saved.Channel != expected.Channel {
		return fmt.Errorf("管理画面を開き直した後に%sを確認できませんでした。", widthName(width))
	}
	return nil
}

func (b *routerBrowser) reload(parent context.Context) (routerSnapshot, error) {
	ctx, cancel := context.WithTimeout(b.ctx, 12*time.Second)
	defer cancel()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	if err := parent.Err(); err != nil {
		return routerSnapshot{}, err
	}
	if err := chromedp.Run(ctx, chromedp.Reload()); err != nil {
		return routerSnapshot{}, err
	}
	for attempt := 0; attempt < 12; attempt++ {
		if err := waitContext(parent, time.Second); err != nil {
			return routerSnapshot{}, err
		}
		if state, err := b.read(parent, "navigate"); err == nil {
			return state, nil
		}
	}
	return routerSnapshot{}, errors.New("管理画面を読み直せませんでした。")
}

func waitContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
