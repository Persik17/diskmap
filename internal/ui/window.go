package ui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// ErrNoBrowser means nothing was found that can host the window.
var ErrNoBrowser = errors.New("ui: no Chromium browser found")

// Open shows the window.
//
// Chromium's app mode gives a plain window with no tabs, no address bar and
// no browser menus, which is the difference between "a page in a browser"
// and something that reads as a program. Edge ships with Windows, so on the
// machine this was written for there is always a host; elsewhere Chrome or
// Chromium will do. If none is present the caller falls back to the default
// browser, which still works and just looks like a tab.
func Open(url string) error {
	bin, err := findChromium()
	if err != nil {
		return err
	}

	cmd := exec.Command(bin,
		"--app="+url,
		"--window-size=1180,820",
		"--disable-background-networking",
		"--no-first-run",
		"--no-default-browser-check",
	)
	if err := cmd.Start(); err != nil {
		return err
	}

	// The process is not waited on: Chromium forks, and when a browser is
	// already running this one hands the window to the existing instance and
	// exits immediately. Window lifetime is tracked by the heartbeat
	// instead, which is the only signal that actually means "still open".
	go func() { _ = cmd.Wait() }()
	return nil
}

// OpenDefault asks the operating system to open the URL however it likes.
// The fallback when no Chromium is installed.
func OpenDefault(url string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func findChromium() (string, error) {
	for _, c := range candidates() {
		if c == "" {
			continue
		}
		if filepath.IsAbs(c) {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c, nil
			}
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}
	return "", ErrNoBrowser
}

func candidates() []string {
	switch runtime.GOOS {
	case "windows":
		pf := os.Getenv("ProgramFiles")
		pf86 := os.Getenv("ProgramFiles(x86)")
		local := os.Getenv("LOCALAPPDATA")
		return []string{
			filepath.Join(pf86, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(pf, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(pf, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(pf86, `Google\Chrome\Application\chrome.exe`),
			filepath.Join(local, `Google\Chrome\Application\chrome.exe`),
		}
	case "darwin":
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	default:
		return []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"}
	}
}
