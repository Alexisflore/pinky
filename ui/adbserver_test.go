package ui

import (
	"errors"
	"slices"
	"testing"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

// cutOffApp is the three phones with the Galaxy on the network, where the
// computer's adb server cannot reach it though Pinky can.
func cutOffApp(t *testing.T) (*testApp, string) {
	t.Helper()
	const id = "galaxy-s25"
	ta := newTestApp(t, fakeapi.ThreePhones)
	ta.api.CutOffServer(id)
	ta.waitFor(t, "the Galaxy cut off", func() bool { d := ta.device(id); return d != nil && serverCutOff(*d) })
	return ta, id
}

// TestServerCutOffPage: the page of an Android phone on the network that
// the computer's adb server cannot reach, though Pinky can (the Mi 10 Pro
// on 2026-12-06), says why in the person's language and offers Restart adb
// server… instead of Reconnect; the sidebar's status line says it too. The
// restart asks first, saying that every phone and program on the server
// disconnects, and nothing restarts until the person confirms; then a
// notice says the phone is coming back, and it is. One that fails says why.
func TestServerCutOffPage(t *testing.T) {
	for _, lang := range testLanguages() {
		t.Run(lang, func(t *testing.T) {
			ta, id := cutOffApp(t)
			ta.sel = id
			tt := mg.NewTester(ta.view, 1280, 820)
			inLanguage(t, lang, tt)
			tt.Frame()
			mustHave(t, tt, locales.PhoneServerNoNetwork("Galaxy S25"), locales.PhoneServerRestart(),
				locales.GwStatusServerNoNetwork()) // the sidebar's status line
			if hasText(tt, locales.PhoneReconnect()) {
				t.Errorf("Reconnect for a phone the adb server cannot reach: %q", tt.Texts())
			}
			if !hasText(tt, locales.PhoneCheckup()) {
				t.Errorf("no Checkup: %q", tt.Texts())
			}

			// Asked, and cancelled: nothing restarts.
			if err := tt.Click(locales.PhoneServerRestart()); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			mustHave(t, tt, locales.PhoneServerRestartTitle(), locales.PhoneServerRestartMessage())
			if err := tt.Click(locales.SettingsCancel()); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if hasText(tt, locales.PhoneServerRestartTitle()) || len(ta.api.ServerRestarts()) != 0 {
				t.Fatalf("after Cancel: restarts %q, %q", ta.api.ServerRestarts(), tt.Texts())
			}

			// Asked, and confirmed.
			if err := tt.Click(locales.PhoneServerRestart()); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if len(ta.api.ServerRestarts()) != 0 {
				t.Fatal("restarted before the person confirmed")
			}
			if err := tt.Click(locales.PhoneServerRestartConfirm()); err != nil {
				t.Fatal(err)
			}
			ta.waitFor(t, "the restart", func() bool { return len(ta.api.ServerRestarts()) == 1 && !ta.srv.restarting })
			if got := ta.api.ServerRestarts(); got[0] != id {
				t.Errorf("restarted for %q", got)
			}
			if want := locales.PhoneServerRestarted("Galaxy S25"); !slices.Contains(ta.toasts, want) {
				t.Errorf("toasts %q, want %q", ta.toasts, want)
			}
			ta.waitFor(t, "the Galaxy back", func() bool { d := ta.device(id); return d != nil && d.Info.State == driver.StateOnline })

			// One that fails says why.
			err := errors.New("adb kill-server: exit status 1")
			ta.api.SetServerRestartError(err)
			ta.api.CutOffServer(id)
			ta.waitFor(t, "cut off again", func() bool { d := ta.device(id); return d != nil && serverCutOff(*d) })
			ta.toasts = nil
			tt.Frame()
			if err := tt.Click(locales.PhoneServerRestart()); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click(locales.PhoneServerRestartConfirm()); err != nil {
				t.Fatal(err)
			}
			ta.waitFor(t, "the failed restart", func() bool { return len(ta.api.ServerRestarts()) == 2 && !ta.srv.restarting })
			if want := locales.PhoneServerRestartFailed(errText(err)); !slices.Equal(ta.toasts, []string{want}) {
				t.Errorf("toasts %q, want %q", ta.toasts, want)
			}
			tt.Frame()
			if d := ta.device(id); d == nil || !serverCutOff(*d) || !hasText(tt, locales.PhoneServerRestart()) {
				t.Errorf("after a failed restart: %+v, %q", d, tt.Texts())
			}
		})
	}
}

// TestServerCutOffCheckup: while the adb server cannot reach a phone on the
// network, the checkup's item for the computer offers Restart adb server…
// too, which asks first: in the checkup of the phone it cannot reach, and
// in that of a phone on a cable, which disconnects for a moment as well.
func TestServerCutOffCheckup(t *testing.T) {
	ta, id := cutOffApp(t)
	ta.sel = id
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	if err := tt.Click(locales.PhoneCheckup()); err != nil {
		t.Fatal(err)
	}
	ta.frameUntil(t, tt, "the checkup", func() bool { r := ta.checkupOf(id); return r != nil && r.have })
	mustHave(t, tt, locales.CheckHostADBNoNetwork(), locales.PhoneServerRestart())
	if err := tt.Click(locales.PhoneServerRestart()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	mustHave(t, tt, locales.PhoneServerRestartTitle(), locales.PhoneServerRestartMessage())
	if len(ta.api.ServerRestarts()) != 0 {
		t.Fatal("restarted before the person confirmed")
	}
	if err := tt.Click(locales.PhoneServerRestartConfirm()); err != nil {
		t.Fatal(err)
	}
	ta.waitFor(t, "the restart", func() bool { return len(ta.api.ServerRestarts()) == 1 && !ta.srv.restarting })

	// A phone on a cable, while the server cannot reach the Galaxy.
	ta.api.CutOffServer(id)
	ta.waitFor(t, "cut off again", func() bool { d := ta.device(id); return d != nil && serverCutOff(*d) })
	pixel := ta.device("pixel-9")
	if pixel == nil || pixel.Info.Connection != "usb" {
		t.Fatalf("the Pixel: %+v", pixel)
	}
	ta.openCheckup(*pixel)
	ta.frameUntil(t, tt, "the Pixel's checkup", func() bool { r := ta.checkupOf("pixel-9"); return r != nil && r.have })
	mustHave(t, tt, locales.CheckHostADBNoNetwork(), locales.PhoneServerRestart())
	if err := tt.Click(locales.PhoneServerRestart()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.PhoneServerRestartConfirm()); err != nil {
		t.Fatal(err)
	}
	ta.waitFor(t, "the Pixel's restart", func() bool { return len(ta.api.ServerRestarts()) == 2 && !ta.srv.restarting })
	if got := ta.api.ServerRestarts(); got[1] != "pixel-9" {
		t.Errorf("restarted for %q", got)
	}
}

// TestNoServerRestartWithoutGateway: without the gateway's restart (a
// client of a gateway that has none), the page of a phone the server cannot
// reach still says why, with Reconnect as for any offline phone.
func TestNoServerRestartWithoutGateway(t *testing.T) {
	ta, id := cutOffApp(t)
	ta.app.api = noServerRestart{ta.api}
	ta.sel = id
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	mustHave(t, tt, locales.PhoneServerNoNetwork("Galaxy S25"), locales.PhoneReconnect(), locales.PhoneCheckup())
	if hasText(tt, locales.PhoneServerRestart()) {
		t.Errorf("Restart adb server… without the gateway's restart: %q", tt.Texts())
	}
}

// noServerRestart is the fake without its restart of the adb server.
type noServerRestart struct{ *fakeapi.API }

func (noServerRestart) RestartServer() {} // not serverRestarter's
