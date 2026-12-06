package fakeapi

import (
	"context"
	"slices"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
)

// serverCutOffDetail is what the Android driver says of a phone on the
// network that the computer's adb server cannot reach, a server another
// program started and uses (internal/driver/android/offnet.go).
const serverCutOffDetail = "The adb server cannot reach the phone on the network, though Pinky can: another program started it, " +
	"and Pinky leaves it running while phones or other programs may use it. " +
	"Restart it from the phone's page in Pinky (they disconnect), or quit that program"

// serverHostCheck is the computer's item that the gateway puts first in an
// Android phone's checkup while the adb server cannot reach a phone on the
// network (the Android driver's CheckHost).
var serverHostCheck = driver.Check{ID: driver.CheckHost, Status: driver.CheckFail, Fix: "adb_no_network",
	Detail: "Android's adb server cannot reach phones on the local network: it got no route to 192.168.1.42:41000, which Pinky reaches."}

// serverCutOffLocked reports whether the adb server cannot reach a phone
// on the network: one listed so, until RestartServer brings it back.
func (a *API) serverCutOffLocked() bool {
	return slices.ContainsFunc(a.devices, func(d *device) bool { return d.info.Setup == driver.SetupServerNoNetwork })
}

// CutOffServer shows an Android phone as the driver lists one on the
// network that the computer's adb server cannot reach, though Pinky can
// (driver.SetupServerNoNetwork).
func (a *API) CutOffServer(deviceID string) {
	a.mu.Lock()
	if d := a.device(deviceID); d != nil {
		d.info.Connection = "wifi"
		setStep(&d.info, driver.Info{State: driver.StateOffline, Setup: driver.SetupServerNoNetwork, Detail: serverCutOffDetail})
	}
	a.mu.Unlock()
	a.emit(gateway.Event{Kind: gateway.EventDevices, DeviceID: deviceID})
}

// RestartServer implements the client's restart of the adb server
// (gateway.RestartServer): the phones it could not reach come back online,
// or it fails with what SetServerRestartError set.
func (a *API) RestartServer(ctx context.Context, deviceID string) error {
	a.mu.Lock()
	a.srvRestarts = append(a.srvRestarts, deviceID)
	err := a.srvErr
	var back []string
	if err == nil {
		for _, d := range a.devices {
			if d.info.Setup == driver.SetupServerNoNetwork {
				setStep(&d.info, driver.Info{State: driver.StateOnline})
				back = append(back, d.info.ID)
			}
		}
	}
	a.mu.Unlock()
	for _, id := range back {
		a.emit(gateway.Event{Kind: gateway.EventDevices, DeviceID: id})
	}
	return err
}

// ServerRestarts returns the phones RestartServer was called for.
func (a *API) ServerRestarts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.srvRestarts)
}

// SetServerRestartError makes RestartServer fail with err.
func (a *API) SetServerRestartError(err error) {
	a.mu.Lock()
	a.srvErr = err
	a.mu.Unlock()
}
