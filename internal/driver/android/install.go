package android

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/driver/android/adb"
	"github.com/DIYgod/pinky/internal/driver/android/companion"
)

// adbRunner lets the companion client use the driver's adb client instead
// of the adb command-line tool.
type adbRunner struct {
	c      *adb.Client
	serial string
}

// Shell implements companion.Runner; a non-zero exit status is an error.
func (r adbRunner) Shell(ctx context.Context, cmd string) (string, error) {
	res, err := r.c.Run(ctx, r.serial, cmd)
	if err != nil {
		return "", wrapErr(err)
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(string(res.Stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(res.Stdout))
		}
		return string(res.Stdout), fmt.Errorf("adb shell %s: exit status %d: %s", firstWord(cmd), res.ExitCode, msg)
	}
	return string(res.Stdout), nil
}

// Forward implements companion.Runner.
func (r adbRunner) Forward(ctx context.Context, remote string) (string, error) {
	local, err := r.c.Forward(ctx, r.serial, "tcp:0", remote, false)
	if err != nil {
		return "", wrapErr(err)
	}
	return net.JoinHostPort("127.0.0.1", strings.TrimPrefix(local, "tcp:")), nil
}

// RemoveForward implements companion.Runner.
func (r adbRunner) RemoveForward(ctx context.Context, local string) error {
	_, port, err := net.SplitHostPort(local)
	if err != nil {
		return err
	}
	return wrapErr(r.c.RemoveForward(ctx, r.serial, "tcp:"+port))
}

// Install implements companion.Runner like `adb install -r`: it pushes the
// APK to a temporary file and installs it with the package manager.
func (r adbRunner) Install(ctx context.Context, apk string) error {
	f, err := os.Open(apk)
	if err != nil {
		return err
	}
	defer f.Close()
	var b [6]byte
	_, _ = rand.Read(b[:])
	remote := "/data/local/tmp/pinky-companion-" + hex.EncodeToString(b[:]) + ".apk"
	if err := r.c.Push(ctx, r.serial, f, remote, 0o644, time.Now()); err != nil {
		return wrapErr(err)
	}
	res, err := r.c.Run(ctx, r.serial, "pm install -r -t "+remote+"; status=$?; rm -f "+remote+"; exit $status")
	if err != nil {
		return wrapErr(err)
	}
	out := strings.TrimSpace(string(res.Stdout) + " " + string(res.Stderr))
	if res.ExitCode != 0 || !strings.Contains(out, "Success") {
		return fmt.Errorf("android: install %s: %s", filepath.Base(apk), out)
	}
	return nil
}

func firstWord(s string) string {
	if i := strings.IndexByte(s, ' '); i >= 0 {
		return s[:i]
	}
	return s
}

// errNoCompanionAPK means FindCompanionAPK looked everywhere and found none.
var errNoCompanionAPK = errors.New("android: no companion APK found")

// companionAPKCandidates lists where FindCompanionAPK looks, in order.
func companionAPKCandidates() []string {
	var c []string
	if p := os.Getenv("PINKY_COMPANION_APK"); p != "" {
		c = append(c, p)
	}
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		dir := filepath.Dir(exe)
		c = append(c,
			filepath.Join(dir, "pinky-android.apk"),
			// Pinky.app/Contents/MacOS/pinky -> Pinky.app/Contents/Resources
			filepath.Join(dir, "..", "Resources", "pinky-android.apk"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		c = append(c, filepath.Join(wd, "android", "companion", "app", "build", "outputs", "apk", "debug", "app-debug.apk"))
	}
	return c
}

// FindCompanionAPK returns the companion APK to install: $PINKY_COMPANION_APK,
// then pinky-android.apk next to the executable, then
// ../Resources/pinky-android.apk relative to it (a macOS app bundle),
// then the debug build under the working directory
// (android/companion/app/build/outputs/apk/debug/app-debug.apk).
func FindCompanionAPK() (string, error) {
	cands := companionAPKCandidates()
	for _, p := range cands {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return filepath.Clean(p), nil
		}
	}
	return "", fmt.Errorf("%w; looked in %s", errNoCompanionAPK, strings.Join(cands, ", "))
}

// CompanionInstall says what SetUpCompanion or ReplaceCompanion did.
type CompanionInstall struct {
	APK       string            // the bundled APK compared or installed
	Bundled   companion.Version // its version; zero when it has no version file
	Before    companion.Version // the installed version before; zero when it was missing
	Installed bool              // the APK was installed
	// Replaced: an installed build signed with another key was removed,
	// all of its data with it, and the APK installed (ReplaceCompanion
	// only: SetUpCompanion never removes anything). OldPublicKey: that
	// build was signed with the old public key. Removed: the build was
	// removed, and the APK then did not install, so the phone has none.
	Replaced, OldPublicKey, Removed bool
}

// CompanionState implements driver.CompanionInstaller: missing (or no_apk
// when Pinky has no APK to install either); public_key when the installed
// build is signed with the public key of the builds until 2026-11-08 and
// the bundled APK with another; signed_elsewhere when it is signed with
// another key, as the certificate of its APK on the phone shows where
// dumpsys does not show the bundled APK's signer (checkSigner), or refused
// an update in place as signed with one where that certificate could not
// be read (refusedInPlace); outdated when the
// installed versionCode is lower than the bundled APK's; on when its
// accessibility service is on now (an agent works, or the person turned
// it on), manual_on instead on a phone where only the person can turn it
// on, which then stays on until they turn it off; manual when it is off
// and the phone did not keep the driver's last change to its accessibility
// settings, so only the person can turn it on; off when it is off and did
// not come on the last time the driver tried; ready otherwise: Pinky turns
// it on while an agent works.
func (d *Device) CompanionState(ctx context.Context) (driver.CompanionState, error) {
	c := d.newCompanion()
	defer c.Close()
	b, installed, err := c.InstalledPackage(ctx)
	if err != nil {
		return "", wrapErr(err)
	}
	apk, apkErr := FindCompanionAPK()
	if !installed {
		if apkErr != nil {
			return driver.CompanionNoAPK, nil
		}
		return driver.CompanionMissing, nil
	}
	if apkErr == nil {
		if _, bundled, err := apkVersion(apk); err == nil {
			inst, _ := d.checkSigner(ctx, c, b, bundled)
			switch {
			case inst.SignedElsewhere(bundled) && inst.Signer == companion.OldPublicSigner:
				return driver.CompanionPublicKey, nil
			case d.signedElsewhere(inst, bundled):
				return driver.CompanionSignedElsewhere, nil
			case inst.Code > 0 && inst.Code < bundled.Code:
				return driver.CompanionOutdated, nil
			}
		}
	}
	manual := d.companionManualPhone()
	on := driver.CompanionOn
	if manual {
		on = driver.CompanionManualOn
	}
	if d.companionInUse() {
		return on, nil
	}
	listed, err := c.Enabled(ctx)
	if err != nil {
		return "", wrapErr(err)
	}
	if listed {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if _, err := c.Ping(pctx); err == nil {
			if manual {
				// The person just turned it on, maybe with no task in
				// sight: keep the app's backstop from turning it off a
				// minute after the last computer left.
				d.keepOn(pctx, c)
			}
			return on, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if d.companionManual() {
		return driver.CompanionManual, nil
	}
	if d.companionFailure() != nil {
		return driver.CompanionOff, nil
	}
	return driver.CompanionReady, nil
}

// InstallCompanion implements driver.CompanionInstaller with SetUpCompanion.
func (d *Device) InstallCompanion(ctx context.Context) error {
	_, err := d.SetUpCompanion(ctx, false)
	return err
}

// ReplaceCompanion implements driver.CompanionReplacer: SetUpCompanion,
// except that a build signed with another key is removed, all of the app's
// data with it, and the APK installed in its place, once the phone took
// the APK over USB (installCompanionAPK). The client calls it only once
// the person confirmed that.
func (d *Device) ReplaceCompanion(ctx context.Context) (driver.CompanionReplace, error) {
	res, err := d.setUpCompanion(ctx, false, true)
	r := driver.CompanionReplace{From: versionLine(res.Before), Replaced: res.Replaced, OldPublicKey: res.OldPublicKey, Removed: res.Removed}
	switch {
	case res.Installed:
		r.To = versionLine(res.Bundled)
	case !res.Removed:
		r.To = r.From
	}
	return r, err
}

// SetUpCompanion installs the bundled companion APK when the phone has none
// or an older build (or, with force, any build that differs from it), and
// checks that its accessibility service comes on, keeping the person's
// other services. It is for setup only, when the person asks: the driver
// never installs anything by itself. It never removes an installed build:
// one signed with another key, which Android does not update in place, is
// left as it is, with driver.ErrNeedsReplace (ReplaceCompanion replaces
// it). On phones whose Google Play Protect checks adb installs, the phone
// asks the person to allow the app, and the install waits for the answer,
// up to ctx. The service goes off again a few seconds later, unless an
// agent works on the phone (Pinky turns it on only while one does) or it
// stays on as after a task (companionKept), for Pinky on the phone, say.
func (d *Device) SetUpCompanion(ctx context.Context, force bool) (CompanionInstall, error) {
	return d.setUpCompanion(ctx, force, false)
}

// setUpCompanion is SetUpCompanion, and with replace ReplaceCompanion.
func (d *Device) setUpCompanion(ctx context.Context, force, replace bool) (CompanionInstall, error) {
	var res CompanionInstall
	c := d.newCompanion()
	defer c.Close()
	b, installed, err := c.InstalledPackage(ctx)
	if err != nil {
		return res, wrapErr(err)
	}
	apk, apkErr := FindCompanionAPK()
	res.APK = apk
	if apkErr == nil {
		_, res.Bundled, _ = apkVersion(apk)
	}
	if installed {
		res.Before, _ = d.checkSigner(ctx, c, b, res.Bundled)
	}
	need := !installed || res.Bundled.Code > 0 && res.Before.Code < res.Bundled.Code || d.signedElsewhere(res.Before, res.Bundled)
	if !need && force && apkErr == nil {
		local, err := fileSHA256(apk)
		if err != nil {
			return res, err
		}
		remote, err := c.InstalledSHA256(ctx)
		need = err != nil || remote != local
	}
	if need {
		if apkErr != nil {
			return res, fmt.Errorf("%w: %w", apkErr, driver.ErrUnsupported)
		}
		if err := d.installCompanionAPK(ctx, c, apk, installed, replace, &res); err != nil {
			return res, err
		}
	}
	return res, d.tryCompanion(ctx)
}

// tryCompanion turns the service on through the driver's own link, as a
// task would, so that a phone that refuses (settings changes over USB)
// says so now; it goes off again a few seconds later unless an agent works.
func (d *Device) tryCompanion(ctx context.Context) error {
	k := &d.comp
	k.mu.Lock()
	defer k.mu.Unlock()
	k.checked, k.retryAt = false, time.Time{}
	if k.on {
		k.evMu.Lock()
		live := k.live
		k.evMu.Unlock()
		if live {
			return nil
		}
		d.companionOffLocked("its event stream ended")
	}
	if err := d.companionOnLocked(ctx); err != nil {
		if ctx.Err() == nil {
			d.cfg.logf("android: %s: setting up the companion: %v", d.info.ID, err)
		}
		var cause error = err
		if f := k.failed; f != nil {
			cause = f
		}
		return wrapErr(cause)
	}
	return nil
}

// installCompanionAPK installs the APK, over the installed build if there
// is one (installed, res.Before). A build signed with another key, known
// to be or found so by the install (INSTALL_FAILED_UPDATE_INCOMPATIBLE), is
// left as it is, with driver.ErrNeedsReplace, unless replace: then the
// install over it is the check that the phone takes the APK over USB, as
// Android refuses an update for its key only after the install's other
// checks (Google Play Protect's, and the phone's own rules for installs
// over USB, such as Xiaomi's Install via USB). Any other refusal ends it
// with nothing removed; only that one has replaceCompanion remove the
// build and install the APK.
func (d *Device) installCompanionAPK(ctx context.Context, c *companion.Client, apk string, installed, replace bool, res *CompanionInstall) error {
	before, bundled := res.Before, res.Bundled
	elsewhere := installed && d.signedElsewhere(before, bundled)
	if elsewhere && !replace {
		return fmt.Errorf("android: the installed companion is signed with %s: %w", signerLine(before.Signer), driver.ErrNeedsReplace)
	}
	if elsewhere {
		// Not a reason to stop: the person is at the phone, having just
		// confirmed, and the check is whether the install below passes.
		if asks, why := installAsks(ctx, d.companionRunner()); asks {
			d.cfg.logf("android: %s: %s; the phone may ask the person to allow the install, before Pinky removes anything", d.info.ID, why)
		}
	}
	// The app's process goes away during the install: close the driver's
	// link to it first, as UpdateCompanion does, while the app still
	// answers. Closed afterwards, with the new process still starting,
	// nobody would answer that Pinky on the phone keeps the service on, and
	// the service would go off, and on-phone mode with it.
	d.companionOff("updating the app")
	err := c.Install(ctx, apk)
	if installed && incompatible(err) {
		d.noteRefusedInPlace(before, bundled)
		if !replace {
			return fmt.Errorf("%w: %w", err, driver.ErrNeedsReplace)
		}
		d.cfg.logf("android: %s: the phone takes the companion APK but not over the installed one, signed with %s: removing that, and its data, as the person confirmed", d.info.ID, signerLine(before.Signer))
		if err := d.replaceCompanion(ctx, c, apk, res); err != nil {
			return err
		}
		res.Replaced = true
		res.OldPublicKey = before.Signer == companion.OldPublicSigner
		err = nil
	}
	if err != nil {
		return wrapErr(err)
	}
	res.Installed = true
	d.forgetSigner()
	d.cfg.logf("android: %s: installed the companion %s (%d) (replaced: %v)", d.info.ID, res.Bundled.Name, res.Bundled.Code, res.Replaced)
	return nil
}

// incompatible reports whether an install failed because the installed
// build is signed with another key, which Android updates only with a
// build signed with the same.
func incompatible(err error) bool {
	return err != nil && strings.Contains(err.Error(), "INSTALL_FAILED_UPDATE_INCOMPATIBLE")
}

// signedElsewhere reports whether the installed build inst, with the signer
// checkSigner gives, is signed with another key than the bundled one: as
// its certificate shows, or as an update in place found where that could
// not be read (refusedInPlace).
func (d *Device) signedElsewhere(inst, bundled companion.Version) bool {
	return inst.SignedElsewhere(bundled) || d.refusedInPlace(inst, bundled)
}

// refusedInPlace reports whether the installed build inst refused an
// update in place to the bundled build as signed with another key, which
// Android did not show (noteRefusedInPlace). A build installed since, by
// hand say, or another bundled APK, starts afresh.
func (d *Device) refusedInPlace(inst, bundled companion.Version) bool {
	k := &d.comp
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.incompatibleWith != (companion.Version{}) && k.incompatible == inst && k.incompatibleWith == bundled
}

// noteRefusedInPlace remembers that the installed build inst refused an
// update in place to the bundled build as signed with another key.
func (d *Device) noteRefusedInPlace(inst, bundled companion.Version) {
	if bundled == (companion.Version{}) {
		return
	}
	k := &d.comp
	k.mu.Lock()
	k.incompatible, k.incompatibleWith = inst, bundled
	k.mu.Unlock()
}

// signerCheck is what the certificate of the installed build's APK on the
// phone said, for the build dumpsys showed (code, updated, and sigs, its
// signatures= line).
type signerCheck struct {
	code          int
	updated, sigs string
	at            time.Time
	signer        string // the certificate's signer (companion.SignerName); "" when it could not be read
	err           error  // why it could not be read
}

// signerRetry is how long a check that could not read the certificate
// stands before the next one tries again.
const signerRetry = 10 * time.Minute

// checkSigner returns the installed build inst's version with the signer
// the driver goes by, and the check of its certificate behind that, nil
// when there was none. Where dumpsys shows the bundled APK's signer, that
// one. Where it shows another, or none in the form Pinky reads, the
// certificate of the installed APK on the phone decides
// (companion.InstalledCertificate): an Android preview printed its signer
// in another form (issue #279), and taking that for another key offers a
// reinstall, which deletes the app's data, where an update in place keeps
// it. When the certificate cannot be read, the signer is unknown (""), not
// another key: an update or install then tries in place, and Android's
// refusal for the key tells (refusedInPlace). The check stands for the
// build it read until dumpsys shows another or the app is installed or
// removed (forgetSigner), and one that could not read for signerRetry.
func (d *Device) checkSigner(ctx context.Context, c *companion.Client, inst companion.InstalledBuild, bundled companion.Version) (companion.Version, *signerCheck) {
	v := inst.Version
	if bundled.Signer == "" || v.Signer == bundled.Signer {
		return v, nil
	}
	k := &d.comp
	k.signerMu.Lock()
	defer k.signerMu.Unlock()
	chk := k.signer
	if chk == nil || chk.code != inst.Code || chk.updated != inst.Updated || chk.sigs != inst.Signatures ||
		chk.err != nil && time.Since(chk.at) > signerRetry {
		cert, err := c.InstalledCertificate(ctx)
		chk = &signerCheck{code: inst.Code, updated: inst.Updated, sigs: inst.Signatures, at: time.Now(), err: err}
		if err == nil {
			chk.signer = companion.SignerName(cert)
		}
		if err == nil || ctx.Err() == nil {
			k.signer = chk
			d.logSignerCheck(inst, bundled, chk)
		}
	}
	v.Signer = chk.signer
	return v, chk
}

// logSignerCheck logs what a new check of the installed build's
// certificate found, with dumpsys's signatures= line as it printed it, in
// pinky.log at any level (Config.Infof): what decides between an update in
// place and a reinstall that deletes the app's data belongs there.
func (d *Device) logSignerCheck(inst companion.InstalledBuild, bundled companion.Version, chk *signerCheck) {
	switch {
	case chk.err != nil:
		d.cfg.infof("android: %s: could not read the certificate of the installed companion %s on the phone (%v); dumpsys shows %s; trying updates in place, which Android refuses for another key",
			d.info.ID, versionLine(inst.Version), chk.err, sigsLine(inst.Signatures))
	case chk.signer == bundled.Signer:
		d.cfg.infof("android: %s: warning: dumpsys shows %s for the installed companion %s, but its APK is signed with %s, as the bundled build is: updating it in place",
			d.info.ID, sigsLine(inst.Signatures), versionLine(inst.Version), signerLine(chk.signer))
	default:
		d.cfg.infof("android: %s: the installed companion %s is signed with %s (dumpsys shows %s), the bundled build with %s",
			d.info.ID, versionLine(inst.Version), signerLine(chk.signer), sigsLine(inst.Signatures), signerLine(bundled.Signer))
	}
}

// forgetSigner drops the check of the installed build's certificate, once
// the app was installed or removed.
func (d *Device) forgetSigner() {
	k := &d.comp
	k.signerMu.Lock()
	k.signer = nil
	k.signerMu.Unlock()
}

// sigsLine is dumpsys's signatures= line for the log, cut short.
func sigsLine(s string) string {
	switch {
	case s == "":
		return "no signatures line"
	case len(s) > 300:
		return strconv.Quote(s[:300] + "...")
	}
	return strconv.Quote(s)
}

// replaceCompanion removes the installed build and installs the APK, once
// the person confirmed it (ReplaceCompanion) and the phone took the APK
// over USB (installCompanionAPK). The service goes off first, so that
// Android does not rewrite the person's accessibility setting when the
// package goes. The uninstall deletes all of the app's data, and nothing
// brings it back (the app allows no backups): the model keys the person
// saved, their schedules, past tasks, the notes Pinky keeps across tasks
// and the rest of what they set on the phone, on-phone mode among it. An
// update in place keeps all of it. When the build is gone and the APK
// then does not install, res.Removed says so: the phone has no app now.
func (d *Device) replaceCompanion(ctx context.Context, c *companion.Client, apk string, res *CompanionInstall) error {
	d.companionOff("replacing the app")
	if err := c.ForceDisable(ctx); err != nil {
		return wrapErr(err)
	}
	err := c.Uninstall(ctx)
	d.forgetSigner()
	if err != nil {
		// It may have gone all the same, as when the connection dropped
		// before pm answered.
		if _, still, verr := c.InstalledVersion(ctx); verr == nil && !still {
			res.Removed = true
		}
		return wrapErr(err)
	}
	if err := c.Install(ctx, apk); err != nil {
		res.Removed = true
		d.cfg.logf("android: %s: removed the companion, and its data with it, and the new one did not install: %v", d.info.ID, err)
		return wrapErr(err)
	}
	k := &d.comp
	k.mu.Lock()
	k.checked, k.retryAt = false, time.Time{}
	k.incompatible, k.incompatibleWith = companion.Version{}, companion.Version{}
	k.mu.Unlock()
	return nil
}

// signerLine names a signer for the log.
func signerLine(s string) string {
	switch s {
	case "":
		return "unknown key"
	case companion.OldPublicSigner:
		return "the old public key"
	}
	return "key " + s
}

// companionApp is the build of the companion app this Pinky uses: the one
// it carries (the release build in releases, the development build in
// builds from the source), else the release build.
func companionApp() companion.App {
	apk, err := FindCompanionAPK()
	if err != nil {
		return companion.Release
	}
	app, _, err := apkVersion(apk)
	if err != nil {
		return companion.Release
	}
	return app
}

// apkVersion reads a bundled APK's build and version, cached by path, size
// and time.
func apkVersion(apk string) (companion.App, companion.Version, error) {
	fi, err := os.Stat(apk)
	if err != nil {
		return companion.App{}, companion.Version{}, err
	}
	key := fmt.Sprintf("%s|%d|%d", apk, fi.Size(), fi.ModTime().UnixNano())
	apkVersionMu.Lock()
	defer apkVersionMu.Unlock()
	if v, ok := apkVersions[key]; ok {
		return v.app, v.ver, nil
	}
	app, ver, err := companion.APKVersion(apk)
	if err != nil {
		return app, ver, err
	}
	apkVersions[key] = bundledAPK{app, ver}
	return app, ver, nil
}

type bundledAPK struct {
	app companion.App
	ver companion.Version
}

var (
	apkVersionMu sync.Mutex
	apkVersions  = map[string]bundledAPK{}
)

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var (
	_ driver.CompanionInstaller = (*Device)(nil)
	_ driver.CompanionReplacer  = (*Device)(nil)
)
