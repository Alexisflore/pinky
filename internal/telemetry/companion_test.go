package telemetry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
)

// companionScript is what installs and reinstalls of a companionPhone's
// companion app do.
type companionScript struct {
	mu         sync.Mutex
	installErr error
	res        driver.CompanionReplace
	replaceErr error
}

func (s *companionScript) set(installErr error, res driver.CompanionReplace, replaceErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.installErr, s.res, s.replaceErr = installErr, res, replaceErr
}

// companionPhone is a demo Android phone whose companion app installs and
// reinstalls as its script says.
type companionPhone struct {
	driver.Device
	s *companionScript
}

func (p companionPhone) CompanionState(context.Context) (driver.CompanionState, error) {
	return driver.CompanionReady, nil
}

func (p companionPhone) InstallCompanion(context.Context) error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.s.installErr
}

func (p companionPhone) ReplaceCompanion(context.Context) (driver.CompanionReplace, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.s.res, p.s.replaceErr
}

// companionProvider serves demo phones as companionPhones.
type companionProvider struct {
	*demo.Provider
	s *companionScript
}

func (p companionProvider) Open(ctx context.Context, id string) (driver.Device, error) {
	d, err := p.Provider.Open(ctx, id)
	if err != nil {
		return nil, err
	}
	return companionPhone{Device: d, s: p.s}, nil
}

// TestCountsCompanionInstalls: installs and reinstalls of the companion app
// the person asks for count by what they did, through a real gateway. An app
// signed with another key counts apart from other failures, a newer one
// apart from one that only a reinstall replaces, and a reinstall by whether
// it deleted the app's data (also where the new app's service then did not
// come on), kept it, or removed the app and installed nothing. Each passes
// its result and error on as they were, and no counter holds a version, a
// key, Android's error or the phone.
func TestCountsCompanionInstalls(t *testing.T) {
	s := &companionScript{}
	prov := companionProvider{Provider: demo.NewProvider(driver.Android, demo.NewDevice("pixel", "Pixel 9", driver.Android)), s: s}
	g, err := gateway.New(gateway.Options{Providers: []driver.Provider{prov}, NoScreenshots: true,
		PollInterval: 5 * time.Millisecond, DiscoverEvery: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	c := openTest(t, t.TempDir(), &fakeBackend{}, newClock(), true)
	wg := WrapGateway(g, c)
	ctx := context.Background()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := wg.CompanionState(ctx, "pixel"); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("the phone did not open: %v", err)
		}
	}

	for _, err := range []error{
		nil,
		fmt.Errorf("android: the installed companion is signed with key ab12cd34: %w", driver.ErrNeedsReplace),
		fmt.Errorf("android: the installed companion 2026.1108.510 (510) is newer than the bundled 2026.1206.1 (480): %w", driver.ErrNewerElsewhere),
		errors.New("android: install: Failure [INSTALL_FAILED_USER_RESTRICTED: Install canceled by user]"),
	} {
		s.set(err, driver.CompanionReplace{}, nil)
		if got := wg.InstallCompanion(ctx, "pixel"); got != err {
			t.Errorf("InstallCompanion = %v, want %v as it was", got, err)
		}
	}

	refused := errors.New("android: install: Failure [INSTALL_FAILED_VERIFICATION_FAILURE]")
	for _, r := range []struct {
		res driver.CompanionReplace
		err error
	}{
		{driver.CompanionReplace{From: "2026.1101.1 (75)", To: "2026.1206.1 (480)", Replaced: true}, nil},
		{driver.CompanionReplace{From: "2026.1101.1 (75)", To: "2026.1206.1 (480)", Replaced: true, OldPublicKey: true}, nil},
		// Replaced, and then the new app's service did not come on: its
		// data is gone all the same.
		{driver.CompanionReplace{From: "2026.1101.1 (75)", To: "2026.1206.1 (480)", Replaced: true},
			&driver.CompanionStartError{Reason: driver.CompanionStartNotUnlocked, Detail: "the phone was not unlocked since it started"}},
		// In place, and then its service did not come on: nothing was
		// removed, so it counts as a failure.
		{driver.CompanionReplace{From: "2026.1101.1 (75)", To: "2026.1206.1 (480)"},
			&driver.CompanionStartError{Detail: "no answer within 10s"}},
		{driver.CompanionReplace{From: "2026.1101.1 (75)", To: "2026.1206.1 (480)"}, nil},  // in place after all
		{driver.CompanionReplace{From: "2026.1206.1 (480)", To: "2026.1206.1 (480)"}, nil}, // up to date
		{driver.CompanionReplace{To: "2026.1206.1 (480)"}, nil},                            // none was installed
		{driver.CompanionReplace{From: "2026.1101.1 (75)", Removed: true}, errors.New("android: install: Failure [INSTALL_FAILED_INSUFFICIENT_STORAGE]")},
		{driver.CompanionReplace{From: "2026.1108.510 (510)", To: "2026.1108.510 (510)"},
			fmt.Errorf("android: the installed companion is newer than the bundled one: %w", driver.ErrNewerElsewhere)},
		{driver.CompanionReplace{From: "2026.1101.1 (75)", To: "2026.1101.1 (75)"}, refused},
		{driver.CompanionReplace{From: "2026.1101.1 (75)", To: "2026.1101.1 (75)"}, context.DeadlineExceeded},
	} {
		s.set(nil, r.res, r.err)
		res, err := wg.ReplaceCompanion(ctx, "pixel")
		if res != r.res || err != r.err {
			t.Errorf("ReplaceCompanion = %+v, %v, want %+v, %v as they were", res, err, r.res, r.err)
		}
	}
	if _, err := wg.ReplaceCompanion(ctx, "nope"); !errors.Is(err, gateway.ErrUnknownDevice) {
		t.Errorf("ReplaceCompanion of no phone: %v", err)
	}

	got := c.Report().Counts
	want := map[string]int64{
		"companion.installed": 1, "companion.install.needs_replace": 1,
		"companion.install.newer_elsewhere": 1, "companion.install.failed": 1,
		"companion.replaced": 3, "companion.replace.in_place": 2, "companion.replace.installed": 1,
		"companion.replace.removed": 1, "companion.replace.newer_elsewhere": 1, "companion.replace.failed": 2,
		"companion.replace.timeout": 1, "companion.replace.not_found": 1,
	}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("%s = %d, want %d", k, got[k], n)
		}
	}
	if len(got) != len(want) {
		t.Errorf("counted %v, want only %v", got, want)
	}
	for k := range got {
		for _, w := range []string{"pixel", "2026", "480", "ab12", "install_failed", "verification", "storage", "restricted", "service", "unlock"} {
			if strings.Contains(k, w) {
				t.Errorf("a counter holds %q: %s", w, k)
			}
		}
	}
	// A newer app signed with another key, which nothing replaces, never
	// counts as one that only a reinstall replaces.
	if got := errorName(fmt.Errorf("%w: %w", driver.ErrNeedsReplace, driver.ErrNewerElsewhere)); got != "newer_elsewhere" {
		t.Errorf("errorName of both = %q, want newer_elsewhere", got)
	}
}
