package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DIYgod/pinky/internal/driver"
)

// TestCompanionConfigLogs: what the driver keeps in the log at any level,
// such as the line about what `pinky companion install` did, goes to
// pinky.log, after what the app wrote there, and to the fallback when
// pinky.log can't be opened.
func TestCompanionConfigLogs(t *testing.T) {
	const line = "android: phone: companion update in 2.4s: updated in place, keeping its data"
	path := filepath.Join(t.TempDir(), "pinky.log")
	const before = "time=2026-12-06T10:00:00.000+08:00 level=INFO msg=\"the app's line\"\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	var fallback bytes.Buffer
	cfg, closeLog := companionConfig(path, &fallback)
	if cfg.Infof == nil {
		t.Fatal("the driver has no Infof: its lines about the install go nowhere")
	}
	cfg.Infof("android: %s: companion update in %s: updated in place, keeping its data", "phone", "2.4s")
	closeLog()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if !strings.HasPrefix(got, before) {
		t.Errorf("pinky.log lost the app's lines:\n%s", got)
	}
	for _, w := range []string{"level=INFO", `msg="` + line + `"`, "platform=android", `command="pinky companion install"`} {
		if !strings.Contains(got, w) {
			t.Errorf("pinky.log =\n%s\nwant %s in it", got, w)
		}
	}
	if fallback.Len() != 0 {
		t.Errorf("the fallback got %q while pinky.log could be opened", fallback.String())
	}

	cfg, closeLog = companionConfig(filepath.Join(t.TempDir(), "missing", "pinky.log"), &fallback)
	cfg.Infof("android: %s: companion install in 1s: installed afresh", "phone")
	closeLog()
	if !strings.Contains(fallback.String(), "companion install in 1s: installed afresh") {
		t.Errorf("fallback = %q, want the line where pinky.log can't be opened", fallback.String())
	}
}

func TestPickAndroid(t *testing.T) {
	mi := driver.Info{ID: "3e8be48e", Name: "Mi 10 Pro", State: driver.StateOnline}
	pixel := driver.Info{ID: "FA6C20303860", Name: "Pixel", State: driver.StateOnline}
	off := driver.Info{ID: "x", Name: "Old", State: driver.StateOffline}

	if got, err := pickAndroid([]driver.Info{mi, off}, ""); err != nil || got.ID != mi.ID {
		t.Fatalf("only one online: %v %v", got, err)
	}
	if got, err := pickAndroid([]driver.Info{mi, pixel}, "pixel"); err != nil || got.ID != pixel.ID {
		t.Fatalf("by name: %v %v", got, err)
	}
	if got, err := pickAndroid([]driver.Info{mi, pixel}, "3e8be48e"); err != nil || got.ID != mi.ID {
		t.Fatalf("by id: %v %v", got, err)
	}
	if _, err := pickAndroid([]driver.Info{mi, pixel}, ""); err == nil || !strings.Contains(err.Error(), "several") {
		t.Fatalf("two online, none named: %v", err)
	}
	if _, err := pickAndroid([]driver.Info{off}, ""); err == nil || !strings.Contains(err.Error(), "no Android phone") {
		t.Fatalf("none online: %v", err)
	}
	if _, err := pickAndroid([]driver.Info{mi}, "Galaxy"); err == nil {
		t.Fatal("unknown name accepted")
	}
}
