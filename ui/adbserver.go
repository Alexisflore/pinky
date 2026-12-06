package ui

import (
	"context"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
)

// An Android phone on the network that Pinky reaches but the computer's adb
// server does not (driver.SetupServerNoNetwork): on a Mac, the program that
// started the server may lack Local Network access. Pinky restarts such a
// server by itself only while no phone and no other program uses it
// (internal/driver/android/offnet.go). Otherwise the phone's page says why
// it is offline and offers Restart adb server… instead of Reconnect, and so
// does the checkup's item for the computer; the restart asks first, since
// every phone on the server and every other program that uses it
// disconnects.

// serverRestarter restarts the server on the computer that a phone's
// provider goes through (gateway.RestartServer).
type serverRestarter interface {
	RestartServer(ctx context.Context, deviceID string) error
}

// serverState is the restart of the adb server: asked about for which
// phone, and whether it runs.
type serverState struct {
	asking     bool
	askFor     string
	restarting bool
}

// serverCutOff reports whether the adb server cannot reach a phone on the
// network that Pinky reaches.
func serverCutOff(d gateway.DeviceView) bool {
	return d.Info.Setup == driver.SetupServerNoNetwork && d.Info.State != driver.StateOnline
}

// serverRestartButton is Restart adb server…, which asks first
// (serverRestartDialog), where the gateway can restart the server; it
// reports whether it showed. small is the checkup's, under an item's words.
func (a *app) serverRestartButton(c *mg.Context, d gateway.DeviceView, small bool) bool {
	if _, ok := a.api.(serverRestarter); !ok {
		return false
	}
	st := &a.srv
	row := mg.Row(c).Gap(8).AlignItems(mg.Center)
	if small {
		row.Margin(4, 0, 0, 0)
	}
	row.Children(func() {
		label := locales.PhoneServerRestart()
		b := button(c.Key("server-restart-"+d.Info.ID), label, btnOpt{kind: btnPrimary, small: small}).Label(label).Disabled(st.restarting)
		if b.Clicked() {
			st.asking, st.askFor = true, d.Info.ID
		}
		if st.restarting {
			spinner(c)
		}
	})
	return true
}

// serverRestartDialog asks before restarting the adb server for a phone.
func (a *app) serverRestartDialog(c *mg.Context, d gateway.DeviceView) {
	st := &a.srv
	if !st.asking || st.askFor != d.Info.ID {
		return
	}
	if mg.AlertDialog(c.Key("server-restart-ask"), &st.asking, locales.PhoneServerRestartTitle(), locales.PhoneServerRestartMessage(),
		locales.SettingsCancel(), locales.PhoneServerRestartConfirm()) == 1 {
		a.restartServer(d)
	}
	if !st.asking {
		st.askFor = ""
	}
}

// restartServer asks the gateway to restart the adb server, and says how it
// went in a notice.
func (a *app) restartServer(d gateway.DeviceView) {
	r, ok := a.api.(serverRestarter)
	st := &a.srv
	if !ok || st.restarting {
		return
	}
	st.asking, st.askFor, st.restarting = false, "", true
	id, name := d.Info.ID, d.Info.Name
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		err := r.RestartServer(ctx, id)
		a.post(func() {
			st.restarting = false
			if err != nil {
				a.toasts = append(a.toasts, locales.PhoneServerRestartFailed(errText(err)))
				return
			}
			a.toasts = append(a.toasts, locales.PhoneServerRestarted(name))
		})
	}()
}
