package gateway

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// installDev is a demo phone with a companion app to update: its install
// runs until the test lets it finish, and it notes what reached it, in
// order.
type installDev struct {
	*demo.Device
	started chan struct{} // closed as the install starts
	finish  chan struct{} // the install ends once it is closed
	mu      sync.Mutex
	got     []string
}

func (d *installDev) note(s string) {
	d.mu.Lock()
	d.got = append(d.got, s)
	d.mu.Unlock()
}

func (d *installDev) CompanionState(context.Context) (driver.CompanionState, error) {
	return driver.CompanionOutdated, nil
}

func (d *installDev) InstallCompanion(ctx context.Context) error {
	d.note("install")
	close(d.started)
	select {
	case <-d.finish:
	case <-ctx.Done():
		return ctx.Err()
	}
	d.note("installed")
	return nil
}

func (d *installDev) Tap(ctx context.Context, p screen.Point, opt driver.TapOptions) error {
	d.note("tap")
	return d.Device.Tap(ctx, p, opt)
}

var _ driver.CompanionInstaller = (*installDev)(nil)

// The person's Update on the phone's card runs while an agent holds the
// phone, unlike an automatic update, and holds the phone's action lock as
// that does: the agent's tap waits for the install rather than reach the
// app as it is replaced (GitHub issue #279).
func TestInstallCompanionHoldsActions(t *testing.T) {
	ctx := context.Background()
	base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
	dev := &installDev{Device: base, started: make(chan struct{}), finish: make(chan struct{})}
	g := newDevGateway(t, base, dev)
	s, first := connect(t, g, "Order lunch")
	r := ref(t, first, "Dinely")

	installed := make(chan error, 1)
	go func() { installed <- g.InstallCompanion(ctx, "pixel") }()
	<-dev.started
	tapped := make(chan *Result, 1)
	go func() { tapped <- tap(s, r) }()
	select {
	case res := <-tapped:
		t.Fatalf("the tap ran during the install: %q %q %q", res.Status, res.Error, res.Message)
	case <-time.After(200 * time.Millisecond):
	}
	close(dev.finish)
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	mustStatus(t, <-tapped, StatusSettled)
	dev.mu.Lock()
	got := slices.Clone(dev.got)
	dev.mu.Unlock()
	if want := []string{"install", "installed", "tap"}; !slices.Equal(got, want) {
		t.Fatalf("what reached the phone: %q, want %q", got, want)
	}
}
