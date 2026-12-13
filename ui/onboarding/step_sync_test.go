package onboarding

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	appsync "github.com/mslxl/natcatty/application/sync"
	domainsync "github.com/mslxl/natcatty/domain/sync"
	"github.com/mslxl/natcatty/ui/locales"
)

// fakeSync is a thread-safe Sync port double that records every call without
// touching the network or disk.
type fakeSync struct {
	mu sync.Mutex

	snapshot appsync.Snapshot

	setPasswordCalls []string
	setProviderCalls []string
	connectCalls     int
	connectPasswords []string
	webdavCalls      []webdavConnectCall
	s3Calls          []s3ConnectCall
	syncCalls        []appsync.Trigger

	setPasswordErr error
	setProviderErr error
	connectErr     error
	webdavErr      error
	s3Err          error
	syncErr        error

	deviceCode  appsync.DeviceCode
	connectGate chan struct{}
	syncGate    chan struct{}
}

type webdavConnectCall struct {
	password        string
	settings        appsync.WebDAVSettings
	confirmInsecure bool
}

type s3ConnectCall struct {
	password        string
	settings        appsync.S3Settings
	confirmInsecure bool
}

func newFakeSync() *fakeSync {
	return &fakeSync{
		snapshot: appsync.Snapshot{
			Provider: appsync.ProviderGitHub,
			Status:   appsync.StatusNeedsSetup,
			Problem:  appsync.ProblemNotConfigured,
		},
	}
}

func (f *fakeSync) Snapshot() appsync.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshot
}

func (f *fakeSync) SetPassword(password string) error {
	f.mu.Lock()
	f.setPasswordCalls = append(f.setPasswordCalls, password)
	err := f.setPasswordErr
	if err == nil && password != "" {
		f.snapshot.HasPassword = true
	}
	f.mu.Unlock()
	return err
}

func (f *fakeSync) SetProvider(_ context.Context, provider string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setProviderCalls = append(f.setProviderCalls, provider)
	if f.setProviderErr != nil {
		return f.setProviderErr
	}
	f.snapshot.Provider = appsync.NormalizeProvider(provider)
	f.snapshot.Connected = false
	f.snapshot.Login = ""
	f.snapshot.Problem = appsync.ProblemNotConfigured
	f.snapshot.Status = appsync.StatusNeedsSetup
	return nil
}

func (f *fakeSync) Connect(ctx context.Context, password string, onDevice func(appsync.DeviceCode)) error {
	f.mu.Lock()
	f.connectCalls++
	f.connectPasswords = append(f.connectPasswords, password)
	code := f.deviceCode
	gate := f.connectGate
	err := f.connectErr
	if code.UserCode != "" {
		f.snapshot.Status = appsync.StatusAuthorizing
		f.snapshot.DeviceCode = code
	}
	f.mu.Unlock()

	if code.UserCode != "" && onDevice != nil {
		onDevice(code)
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshot.DeviceCode = appsync.DeviceCode{}
	if err != nil {
		f.snapshot.Status = appsync.StatusFailed
		return err
	}
	f.snapshot.Connected = true
	f.snapshot.Login = "octocat"
	f.snapshot.HasPassword = true
	f.snapshot.Status = appsync.StatusIdle
	f.snapshot.Problem = appsync.ProblemNone
	return nil
}

func (f *fakeSync) ConnectWebDAV(_ context.Context, password string, settings appsync.WebDAVSettings, confirmInsecure bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.webdavCalls = append(f.webdavCalls, webdavConnectCall{
		password:        password,
		settings:        settings,
		confirmInsecure: confirmInsecure,
	})
	if f.webdavErr != nil {
		f.snapshot.Status = appsync.StatusFailed
		return f.webdavErr
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(settings.Endpoint)), "http://") && !confirmInsecure {
		f.snapshot.Problem = appsync.ProblemInsecureEndpoint
		f.snapshot.Status = appsync.StatusFailed
		return appsync.ErrInsecureEndpoint
	}
	f.snapshot.Connected = true
	f.snapshot.Provider = appsync.ProviderWebDAV
	f.snapshot.Login = settings.Username + "@dav.test"
	if settings.Username == "" {
		f.snapshot.Login = "dav.test"
	}
	f.snapshot.HasPassword = true
	f.snapshot.WebDAVEndpoint = settings.Endpoint
	f.snapshot.WebDAVAuthType = settings.AuthType
	f.snapshot.WebDAVUsername = settings.Username
	f.snapshot.WebDAVInsecure = strings.HasPrefix(strings.ToLower(strings.TrimSpace(settings.Endpoint)), "http://")
	f.snapshot.Status = appsync.StatusIdle
	f.snapshot.Problem = appsync.ProblemNone
	return nil
}

func (f *fakeSync) ConnectS3(_ context.Context, password string, settings appsync.S3Settings, confirmInsecure bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.s3Calls = append(f.s3Calls, s3ConnectCall{
		password:        password,
		settings:        settings,
		confirmInsecure: confirmInsecure,
	})
	if f.s3Err != nil {
		f.snapshot.Status = appsync.StatusFailed
		return f.s3Err
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(settings.Endpoint)), "http://") && !confirmInsecure {
		f.snapshot.Problem = appsync.ProblemInsecureEndpoint
		f.snapshot.Status = appsync.StatusFailed
		return appsync.ErrInsecureEndpoint
	}
	f.snapshot.Connected = true
	f.snapshot.Provider = appsync.ProviderS3
	f.snapshot.Login = settings.Bucket
	f.snapshot.HasPassword = true
	f.snapshot.S3Endpoint = settings.Endpoint
	f.snapshot.S3Region = settings.Region
	f.snapshot.S3Bucket = settings.Bucket
	f.snapshot.S3Prefix = settings.Prefix
	f.snapshot.S3Insecure = strings.HasPrefix(strings.ToLower(strings.TrimSpace(settings.Endpoint)), "http://")
	f.snapshot.Status = appsync.StatusIdle
	f.snapshot.Problem = appsync.ProblemNone
	return nil
}

func (f *fakeSync) Sync(ctx context.Context, trigger appsync.Trigger) (appsync.Result, error) {
	f.mu.Lock()
	f.syncCalls = append(f.syncCalls, trigger)
	gate := f.syncGate
	err := f.syncErr
	f.snapshot.Status = appsync.StatusSyncing
	f.mu.Unlock()

	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return appsync.Result{Trigger: trigger}, ctx.Err()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		f.snapshot.Status = appsync.StatusFailed
		return appsync.Result{Trigger: trigger}, err
	}
	f.snapshot.Status = appsync.StatusSynced
	f.snapshot.Problem = appsync.ProblemNone
	f.snapshot.LastSyncedAt = time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	return appsync.Result{Trigger: trigger, Action: domainsync.ActionUpload, Uploaded: true, Writes: 1}, nil
}

func openSyncStep(t *testing.T, syncPort Sync, width, height int) (*Wizard, *syncStep, *ui.Tester) {
	t.Helper()
	step := &syncStep{}
	list := []Step{
		&languageStep{},
		step,
		&appearanceStep{},
	}
	var opts []Option
	if syncPort != nil {
		opts = append(opts, WithSync(syncPort))
	}
	wizard := newWizard(list, opts...)
	wizard.Show()
	tester := ui.NewTester(wizard.View, width, height)
	tester.SetLocale("en")
	tester.Frame()

	m := locales.In("en")
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("advance to sync step: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingSyncTitle()) {
		t.Fatalf("did not land on sync step: %v", tester.Texts())
	}
	return wizard, step, tester
}

// waitUntil polls an observable UI/state condition with a hard deadline.
func waitUntil(t *testing.T, tester *ui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		tester.Frame()
		if cond() {
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for %s; texts=%v", desc, tester.Texts())
		}
		<-ticker.C
	}
}

func typeIntoField(t *testing.T, tester *ui.Tester, label, value string) {
	t.Helper()
	// A field's label may be visible while its input is clipped by the footer.
	for range tester.AccessAll() {
		if field, ok := tester.AccessByRole(ui.RoleTextField, label); ok && field.Focused {
			tester.Type(value)
			tester.Frame()
			return
		}
		tester.Key(0, ui.KeyTab)
	}
	t.Fatalf("could not focus text field %q", label)
}

// clickControl scrolls a control into view if needed and clicks it by label.
func clickControl(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	scrollFieldIntoView(t, tester, label)
	if err := tester.Click(label); err != nil {
		t.Fatalf("clicking %q: %v", label, err)
	}
	tester.Frame()
}

func scrollFieldIntoView(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	for range 12 {
		if info, ok := tester.Access(label); ok && info.Bounds.H > 0 && info.Bounds.Y >= 160 && info.Bounds.Y+info.Bounds.H <= 540 {
			return
		}
		if r, ok := tester.Find(label); ok && r.H > 0 && r.Y >= 160 && r.Y+r.H <= 540 {
			return
		}
		tester.Scroll(600, 320, 0, 140)
		tester.Frame()
	}
}

// chooseProvider opens the provider selector showing currentLabel and chooses
// targetLabel, then waits until the async SetProvider completes.
func chooseProvider(t *testing.T, tester *ui.Tester, step *syncStep, currentLabel, targetLabel string) {
	t.Helper()
	// Scroll back to the top of the step form in case an earlier field edit
	// scrolled the provider selector above the fold.
	for range 8 {
		if r, ok := tester.Find(currentLabel); ok && r.H > 0 && r.Y >= 160 && r.Y+r.H <= 540 {
			break
		}
		tester.Scroll(600, 320, 0, -200)
		tester.Frame()
	}
	if err := tester.Click(currentLabel); err != nil {
		t.Fatalf("open provider select (%q): %v", currentLabel, err)
	}
	tester.Frame()
	if err := tester.Click(targetLabel); err != nil {
		t.Fatalf("select provider %q: %v", targetLabel, err)
	}
	waitUntil(t, tester, "provider switch to "+targetLabel, func() bool {
		return !step.busy
	})
}

// assertNoPlaintextSecrets checks every string field on syncStep (including
// nested structs) to ensure none holds any of the supplied secret values.
func assertNoPlaintextSecrets(t *testing.T, step *syncStep, secrets ...string) {
	t.Helper()
	var walk func(path string, v reflect.Value)
	walk = func(path string, v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			got := v.String()
			for _, secret := range secrets {
				if secret != "" && strings.Contains(got, secret) {
					t.Fatalf("plaintext secret leaked in field %s", path)
				}
			}
		case reflect.Struct:
			typ := v.Type()
			for i := range v.NumField() {
				name := typ.Field(i).Name
				walk(path+"."+name, v.Field(i))
			}
		}
	}
	walk("syncStep", reflect.ValueOf(step).Elem())
}

func assertAllStepSecretsCleared(t *testing.T, step *syncStep) {
	t.Helper()
	for _, key := range append(append([]string(nil), syncFormSecretKeys...), syncPendingSecretKeys...) {
		if got := step.secret(key); got != "" {
			t.Fatalf("secret store still retained key %q after completion", key)
		}
	}
}

func TestSyncStepCanBeSkippedWithoutConfiguringSync(t *testing.T) {
	fake := newFakeSync()
	wizard, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	// Default provider selection is None: the provider selector is shown, while
	// credential fields and Connect stay hidden until the user picks a provider.
	for _, want := range []string{
		m.SettingsSyncProvider(),
		m.VaultNone(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("sync step missing %q; texts=%v", want, tester.Texts())
		}
	}
	for _, hidden := range []string{
		m.SettingsSyncMasterPassword(),
		m.SettingsSyncConnect(),
	} {
		if tester.HasText(hidden) {
			t.Fatalf("sync step showed %q while provider is None; texts=%v", hidden, tester.Texts())
		}
	}

	// Switching to a provider and back to None clears any entered secrets and
	// hides the setup form again.
	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderGitHub())
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), "discarded-secret")
	chooseProvider(t, tester, step, m.SettingsSyncProviderGitHub(), m.VaultNone())
	assertAllStepSecretsCleared(t, step)
	if tester.HasText(m.SettingsSyncConnect()) {
		t.Fatalf("Connect stayed visible after switching back to None; texts=%v", tester.Texts())
	}

	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("click Next: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingAppearanceTitle()) {
		t.Fatalf("Next did not advance past sync step: %v", tester.Texts())
	}

	if err := tester.Click(m.OnboardingBack()); err != nil {
		t.Fatalf("click Back: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.OnboardingSkip()); err != nil {
		t.Fatalf("click Skip: %v", err)
	}
	tester.Frame()
	if wizard.Visible() {
		t.Fatal("Skip left the wizard visible")
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.connectCalls != 0 || len(fake.webdavCalls) != 0 || len(fake.s3Calls) != 0 || len(fake.syncCalls) != 0 {
		t.Fatalf("skipping triggered sync operations: connect=%d webdav=%d s3=%d sync=%d",
			fake.connectCalls, len(fake.webdavCalls), len(fake.s3Calls), len(fake.syncCalls))
	}
}

func TestSyncStepRendersGracefullyWithoutSyncPort(t *testing.T) {
	_, _, tester := openSyncStep(t, nil, 1100, 720)
	m := locales.In("en")

	if !tester.HasText(m.SettingsSyncProblemNotConfigured()) {
		t.Fatalf("nil sync port showed no unavailable notice: %v", tester.Texts())
	}
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("click Next without sync port: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingAppearanceTitle()) {
		t.Fatalf("Next did not advance without sync port: %v", tester.Texts())
	}
}

func TestSyncStepConfiguresOAuthProfileRunsImmediateSyncAndClearsSecrets(t *testing.T) {
	fake := newFakeSync()
	fake.deviceCode = appsync.DeviceCode{
		UserCode:        "WXYZ-9876",
		VerificationURI: "https://github.com/login/device",
	}
	fake.connectGate = make(chan struct{})
	fake.syncGate = make(chan struct{})
	var closeConnectOnce, closeSyncOnce sync.Once
	releaseConnect := func() { closeConnectOnce.Do(func() { close(fake.connectGate) }) }
	releaseSync := func() { closeSyncOnce.Do(func() { close(fake.syncGate) }) }
	t.Cleanup(func() {
		releaseConnect()
		releaseSync()
	})

	_, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderGitHub())

	const masterSecret = "correct-horse-battery-staple"
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), masterSecret)

	// Even while typing, the credential must never be stored in a plaintext struct field.
	assertNoPlaintextSecrets(t, step, masterSecret)

	clickControl(t, tester, m.SettingsSyncConnect())

	// Device code and authorizing state appear while Connect is in flight.
	waitUntil(t, tester, "GitHub device code", func() bool {
		return tester.HasText("WXYZ-9876")
	})

	// Release Connect: immediate Sync starts right away and secrets are already cleared.
	releaseConnect()
	waitUntil(t, tester, "immediate sync start", func() bool {
		fake.mu.Lock()
		n := len(fake.syncCalls)
		fake.mu.Unlock()
		return n == 1 && tester.HasText(m.SettingsSyncStatusSyncing())
	})
	assertAllStepSecretsCleared(t, step)

	// Release Sync: success feedback is shown to the user.
	releaseSync()
	waitUntil(t, tester, "immediate sync completion", func() bool {
		return !step.busy && tester.HasText(m.SettingsSyncStatusSynced())
	})

	if !tester.HasText(m.SettingsSyncConnectedAs("octocat")) {
		t.Fatalf("connected identity missing: %v", tester.Texts())
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.setPasswordCalls) != 0 {
		t.Fatalf("SetPassword was called %d times before Connect, want 0", len(fake.setPasswordCalls))
	}
	if fake.connectCalls != 1 || len(fake.connectPasswords) != 1 || fake.connectPasswords[0] != masterSecret {
		t.Fatalf("connect calls = %d passwords = %v", fake.connectCalls, fake.connectPasswords)
	}
	if len(fake.syncCalls) != 1 || fake.syncCalls[0] != appsync.TriggerManual {
		t.Fatalf("sync calls = %v, want [manual]", fake.syncCalls)
	}
	assertNoPlaintextSecrets(t, step, masterSecret)
	assertAllStepSecretsCleared(t, step)
}

func TestSyncStepConfiguresWebDAVWithInsecureGateAndImmediateSync(t *testing.T) {
	fake := newFakeSync()
	_, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderWebDAV())

	const (
		endpoint     = "http://dav.example.test/vault"
		username     = "alice"
		davSecret    = "webdav-super-secret"
		masterSecret = "master-pass-webdav"
	)
	typeIntoField(t, tester, m.SettingsSyncWebDAVEndpoint(), endpoint)
	typeIntoField(t, tester, m.SettingsSyncWebDAVUsername(), username)
	typeIntoField(t, tester, m.SettingsSyncWebDAVPassword(), davSecret)
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), masterSecret)

	// Neither secret may live in plaintext on the step struct.
	assertNoPlaintextSecrets(t, step, davSecret, masterSecret)
	if !tester.HasText(m.SettingsSyncWebDAVInsecureWarning()) {
		t.Fatalf("plain-HTTP WebDAV warning missing: %v", tester.Texts())
	}

	clickControl(t, tester, m.SettingsSyncConnect())
	waitUntil(t, tester, "insecure endpoint confirmation", func() bool {
		return !step.busy && tester.HasText(m.SettingsSyncWebDAVInsecureConfirm())
	})

	// Before confirmation: ConnectWebDAV was attempted once with confirmInsecure=false,
	// Sync has NOT run yet, and frozen secrets still never live in plaintext fields.
	assertNoPlaintextSecrets(t, step, davSecret, masterSecret)
	fake.mu.Lock()
	if len(fake.webdavCalls) != 1 || fake.webdavCalls[0].confirmInsecure {
		fake.mu.Unlock()
		t.Fatalf("first webdav call = %+v, want 1 unconfirmed call", fake.webdavCalls)
	}
	if len(fake.syncCalls) != 0 {
		fake.mu.Unlock()
		t.Fatalf("sync ran before insecure confirmation: %v", fake.syncCalls)
	}
	fake.mu.Unlock()

	// Confirming retries ConnectWebDAV with confirmInsecure=true, runs immediate Sync,
	// reports success, and clears all secrets.
	clickControl(t, tester, m.SettingsSyncWebDAVInsecureConfirm())
	waitUntil(t, tester, "confirmed WebDAV immediate sync", func() bool {
		return !step.busy && tester.HasText(m.SettingsSyncStatusSynced())
	})

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.webdavCalls) != 2 || !fake.webdavCalls[1].confirmInsecure {
		t.Fatalf("webdav calls = %+v, want second call confirmed", fake.webdavCalls)
	}
	got := fake.webdavCalls[1].settings
	if got.Endpoint != endpoint || got.Username != username || got.Password != davSecret {
		t.Fatalf("confirmed webdav settings = %+v", got)
	}
	if len(fake.syncCalls) != 1 || fake.syncCalls[0] != appsync.TriggerManual {
		t.Fatalf("sync calls = %v, want [manual]", fake.syncCalls)
	}
	assertNoPlaintextSecrets(t, step, davSecret, masterSecret)
	assertAllStepSecretsCleared(t, step)
}

func TestSyncStepConfiguresS3ProfileRunsImmediateSyncAndClearsSecrets(t *testing.T) {
	fake := newFakeSync()
	_, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderS3())

	const (
		endpoint     = "https://s3.example.test"
		region       = "us-east-1"
		bucket       = "vault-bucket"
		accessKey    = "AKIAEXAMPLEKEYID"
		secretKey    = "s3-top-secret-signing-key"
		sessionToken = "s3-session-token-xyz"
		masterSecret = "s3-master-password"
	)
	typeIntoField(t, tester, m.SettingsSyncS3Endpoint(), endpoint)
	typeIntoField(t, tester, m.SettingsSyncS3Region(), region)
	typeIntoField(t, tester, m.SettingsSyncS3Bucket(), bucket)
	typeIntoField(t, tester, m.SettingsSyncS3AccessKeyID(), accessKey)
	typeIntoField(t, tester, m.SettingsSyncS3SecretAccessKey(), secretKey)
	typeIntoField(t, tester, m.SettingsSyncS3SessionToken(), sessionToken)
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), masterSecret)

	assertNoPlaintextSecrets(t, step, accessKey, secretKey, sessionToken, masterSecret)

	clickControl(t, tester, m.SettingsSyncConnect())
	waitUntil(t, tester, "S3 immediate sync", func() bool {
		return !step.busy && tester.HasText(m.SettingsSyncStatusSynced())
	})

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.s3Calls) != 1 {
		t.Fatalf("s3 calls = %d, want 1", len(fake.s3Calls))
	}
	got := fake.s3Calls[0].settings
	for field, matches := range map[string]bool{
		"endpoint": got.Endpoint == endpoint, "region": got.Region == region, "bucket": got.Bucket == bucket,
		"access key": got.AccessKeyID == accessKey, "secret key": got.SecretAccessKey == secretKey,
		"session token": got.SessionToken == sessionToken,
	} {
		if !matches {
			t.Errorf("S3 %s did not match the form input", field)
		}
	}
	if len(fake.syncCalls) != 1 || fake.syncCalls[0] != appsync.TriggerManual {
		t.Fatalf("sync calls = %v, want [manual]", fake.syncCalls)
	}
	assertNoPlaintextSecrets(t, step, accessKey, secretKey, sessionToken, masterSecret)
	assertAllStepSecretsCleared(t, step)
}

func TestSyncStepReportsImmediateSyncFailureWithoutBlockingWizard(t *testing.T) {
	fake := newFakeSync()
	fake.syncErr = appsync.ErrNetwork
	_, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderGitHub())
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), "master-pass")
	clickControl(t, tester, m.SettingsSyncConnect())

	waitUntil(t, tester, "immediate sync failure report", func() bool {
		return !step.busy && tester.HasText(m.SettingsSyncStatusFailed())
	})

	if !tester.HasText(m.SettingsSyncProblemNetwork()) {
		t.Fatalf("expected localized network failure detail; texts=%v", tester.Texts())
	}
	// Raw Go error text must never be rendered.
	if tester.HasText(appsync.ErrNetwork.Error()) {
		t.Fatalf("raw Go error text leaked into UI: %v", tester.Texts())
	}

	// Failure never blocks moving on in the wizard.
	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("click Next after failed sync: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingAppearanceTitle()) {
		t.Fatalf("Next did not advance after sync failure: %v", tester.Texts())
	}
}

func TestSyncStepConnectFailureSkipsImmediateSyncAndDoesNotBlock(t *testing.T) {
	fake := newFakeSync()
	fake.connectErr = errors.New("raw provider failure text")
	_, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderGitHub())
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), "master-pass")
	clickControl(t, tester, m.SettingsSyncConnect())

	waitUntil(t, tester, "connect failure report", func() bool {
		return !step.busy && tester.HasText(m.SettingsSyncOperationFailed())
	})

	if tester.HasText("raw provider failure text") {
		t.Fatalf("raw Go error text leaked into UI: %v", tester.Texts())
	}
	fake.mu.Lock()
	syncCount := len(fake.syncCalls)
	fake.mu.Unlock()
	if syncCount != 0 {
		t.Fatalf("Sync ran %d times after failed Connect, want 0", syncCount)
	}

	if err := tester.Click(m.OnboardingNext()); err != nil {
		t.Fatalf("click Next after failed connect: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.OnboardingAppearanceTitle()) {
		t.Fatalf("Next did not advance after connect failure: %v", tester.Texts())
	}
}

func TestSyncStepKeepsWizardFooterVisibleOnDesktopAndMobile(t *testing.T) {
	m := locales.In("en")
	sizes := []struct {
		name          string
		width, height int
	}{
		{name: "desktop", width: 1100, height: 720},
		{name: "mobile", width: 390, height: 844},
	}

	for _, tc := range sizes {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeSync()
			_, step, tester := openSyncStep(t, fake, tc.width, tc.height)
			chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderS3())

			for _, button := range []string{m.SettingsSyncConnect(), m.OnboardingSkip(), m.OnboardingBack(), m.OnboardingNext()} {
				rect, ok := tester.Find(button)
				if !ok {
					t.Fatalf("%s: button %q not found; texts=%v", tc.name, button, tester.Texts())
				}
				if rect.X < 0 || rect.Y < 0 || rect.X+rect.W > float32(tc.width) || rect.Y+rect.H > float32(tc.height) {
					t.Fatalf("%s: button %q out of bounds: %+v in %dx%d",
						tc.name, button, rect, tc.width, tc.height)
				}
			}

			if err := tester.Click(m.OnboardingNext()); err != nil {
				t.Fatalf("%s: clicking Next failed: %v", tc.name, err)
			}
			tester.Frame()
			if !tester.HasText(m.OnboardingAppearanceTitle()) {
				t.Fatalf("%s: Next did not advance from S3 sync step: %v", tc.name, tester.Texts())
			}
		})
	}
}

func TestSyncStepShowsValidationErrorsOverNotConfiguredSnapshot(t *testing.T) {
	fake := newFakeSync()
	_, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderGitHub())

	// Clicking Connect with no master password must report password-required,
	// not the unconnected snapshot's ProblemNotConfigured.
	clickControl(t, tester, m.SettingsSyncConnect())
	if !tester.HasText(m.SettingsSyncProblemPasswordRequired()) {
		t.Fatalf("missing password did not show password-required error; texts=%v", tester.Texts())
	}
	if tester.HasText(m.SettingsSyncProblemNotConfigured()) {
		t.Fatalf("validation error was masked by ProblemNotConfigured; texts=%v", tester.Texts())
	}

	// Switching to WebDAV (which also leaves ProblemNotConfigured) and submitting
	// an incomplete form must report the WebDAV invalid-endpoint error.
	chooseProvider(t, tester, step, m.SettingsSyncProviderGitHub(), m.SettingsSyncProviderWebDAV())
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), "master-pass")
	clickControl(t, tester, m.SettingsSyncConnect())
	if !tester.HasText(m.SettingsSyncProblemInvalidEndpoint()) {
		t.Fatalf("incomplete WebDAV form did not show invalid-endpoint error; texts=%v", tester.Texts())
	}
	if tester.HasText(m.SettingsSyncProblemNotConfigured()) {
		t.Fatalf("WebDAV validation error was masked by ProblemNotConfigured; texts=%v", tester.Texts())
	}

	// Switching to S3 and submitting an incomplete form must report the S3
	// invalid-endpoint error rather than ProblemNotConfigured.
	chooseProvider(t, tester, step, m.SettingsSyncProviderWebDAV(), m.SettingsSyncProviderS3())
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), "master-pass")
	clickControl(t, tester, m.SettingsSyncConnect())
	if !tester.HasText(m.SettingsSyncS3ProblemInvalidEndpoint()) {
		t.Fatalf("incomplete S3 form did not show S3 invalid-endpoint error; texts=%v", tester.Texts())
	}
	if tester.HasText(m.SettingsSyncProblemNotConfigured()) {
		t.Fatalf("S3 validation error was masked by ProblemNotConfigured; texts=%v", tester.Texts())
	}
}

func TestSyncStepCancellingUnconfirmedPlainHTTPNeverCallsSetPassword(t *testing.T) {
	fake := newFakeSync()
	_, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderWebDAV())

	const (
		davSecret    = "unconfirmed-dav-secret"
		masterSecret = "unconfirmed-master-secret"
	)
	typeIntoField(t, tester, m.SettingsSyncWebDAVEndpoint(), "http://dav.example.test/vault")
	typeIntoField(t, tester, m.SettingsSyncWebDAVUsername(), "alice")
	typeIntoField(t, tester, m.SettingsSyncWebDAVPassword(), davSecret)
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), masterSecret)

	clickControl(t, tester, m.SettingsSyncConnect())
	waitUntil(t, tester, "plain-HTTP confirmation prompt", func() bool {
		return !step.busy && tester.HasText(m.SettingsSyncWebDAVInsecureConfirm())
	})

	// Cancel the plain-HTTP prompt: SetPassword must never have been called,
	// Sync must never have run, and every entered/pending secret is wiped.
	clickControl(t, tester, m.SettingsCancel())

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.setPasswordCalls) != 0 {
		t.Fatalf("SetPassword leaked master password before plain-HTTP confirmation: %d calls", len(fake.setPasswordCalls))
	}
	if len(fake.syncCalls) != 0 {
		t.Fatalf("Sync ran after cancelling plain-HTTP confirmation: %v", fake.syncCalls)
	}
	assertNoPlaintextSecrets(t, step, davSecret, masterSecret)
	assertAllStepSecretsCleared(t, step)
}

func TestSyncStepSkipWipesSecretsAndCancelsInFlightWork(t *testing.T) {
	fake := newFakeSync()
	fake.connectGate = make(chan struct{})
	var closeOnce sync.Once
	t.Cleanup(func() { closeOnce.Do(func() { close(fake.connectGate) }) })

	wizard, step, tester := openSyncStep(t, fake, 1100, 720)
	m := locales.In("en")

	chooseProvider(t, tester, step, m.VaultNone(), m.SettingsSyncProviderGitHub())

	const masterSecret = "wiped-on-skip-secret"
	typeIntoField(t, tester, m.SettingsSyncMasterPassword(), masterSecret)

	// Start Connect so a worker context is live and in flight.
	clickControl(t, tester, m.SettingsSyncConnect())
	waitUntil(t, tester, "connect worker started", func() bool {
		fake.mu.Lock()
		n := fake.connectCalls
		fake.mu.Unlock()
		return n == 1
	})

	// Grab the worker context before Skip so we can verify Close() cancels it
	// and wipes the sealed credential that was still held while Connect ran.
	if got := step.secret(secretMasterPassword); got != masterSecret {
		t.Fatalf("expected master secret sealed before Skip, got %q", got)
	}
	wctx, _ := step.workerContext()

	if err := tester.Click(m.OnboardingSkip()); err != nil {
		t.Fatalf("click Skip: %v", err)
	}
	tester.Frame()

	if wizard.Visible() {
		t.Fatal("Skip left the wizard visible")
	}
	if wctx.Err() == nil {
		t.Fatal("skipping the wizard did not cancel the in-flight sync context")
	}
	assertNoPlaintextSecrets(t, step, masterSecret)
	assertAllStepSecretsCleared(t, step)
}
