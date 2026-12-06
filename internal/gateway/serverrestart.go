package gateway

import (
	"context"
	"fmt"

	"github.com/DIYgod/pinky/internal/driver"
)

// RestartServer restarts the server on the computer that a phone's provider
// goes through, when the provider can (driver.ServerRestarter: Android's
// adb server, which on a Mac may lack the Local Network access that Pinky
// has), as the person asked on the phone's page or in its checkup. The
// provider stops the server, whoever started it, and starts its own: every
// phone on it disconnects for a moment, also those on a cable, and tasks on
// them wait as for any short disconnection; other programs that use the
// server lose their connection. Pinky never does this by itself for a
// server that phones or other programs use (internal/driver/android/offnet.go).
func (g *Gateway) RestartServer(ctx context.Context, deviceID string) error {
	g.mu.Lock()
	d := g.devices[deviceID]
	var (
		p    driver.Provider
		name string
	)
	if d != nil {
		p, name = d.provider, d.name() // discovery sets them again under g.mu
	}
	g.mu.Unlock()
	if d == nil {
		return ErrUnknownDevice
	}
	r, ok := p.(driver.ServerRestarter)
	if !ok {
		return fmt.Errorf("%s: %w", name, driver.ErrUnsupported)
	}
	g.log.Info("restarting the phone's server, as the person asked", "platform", p.Platform(), "device", deviceID)
	if err := r.RestartServer(ctx); err != nil {
		g.log.Warn("restart the phone's server", "device", deviceID, "err", err)
		return err
	}
	g.discoverSoon()
	return nil
}
