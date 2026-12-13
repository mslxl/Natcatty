package onboarding

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	appsession "github.com/mslxl/natcatty/application/session"
	appsync "github.com/mslxl/natcatty/application/sync"
	domainsync "github.com/mslxl/natcatty/domain/sync"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
)

// syncStepPhase tracks where the step is in the connect-then-immediate-sync
// flow, so the UI surfaces clear progress and outcome feedback even when a
// worker completes before the next frame.
type syncStepPhase uint8

const (
	syncPhaseIdle syncStepPhase = iota
	syncPhaseConnecting
	syncPhaseSyncing
	syncPhaseSynced
	syncPhaseFailed
)

// Secret-store keys. Every sensitive value entered in the Sync step lives only
// inside MemCredentialStore (AES-256-GCM sealed under a random per-run key)
// and is never held in a plaintext struct field.
const (
	secretMasterPassword        = "master-password"
	secretWebDAVPassword        = "webdav-password"
	secretWebDAVToken           = "webdav-token"
	secretS3AccessKeyID         = "s3-access-key-id"
	secretS3SecretAccessKey     = "s3-secret-access-key"
	secretS3SessionToken        = "s3-session-token"
	secretPendingMasterPassword = "pending-master-password"
	secretPendingWebDAVPassword = "pending-webdav-password"
	secretPendingWebDAVToken    = "pending-webdav-token"
	secretPendingS3AccessKeyID  = "pending-s3-access-key-id"
	secretPendingS3SecretKey    = "pending-s3-secret-access-key"
	secretPendingS3SessionToken = "pending-s3-session-token"
)

const (
	syncProviderNone  = ""
	syncPendingWebDAV = "webdav"
	syncPendingS3     = "s3"
)

var (
	syncFormSecretKeys = []string{
		secretMasterPassword,
		secretWebDAVPassword,
		secretWebDAVToken,
		secretS3AccessKeyID,
		secretS3SecretAccessKey,
		secretS3SessionToken,
	}
	syncPendingSecretKeys = []string{
		secretPendingMasterPassword,
		secretPendingWebDAVPassword,
		secretPendingWebDAVToken,
		secretPendingS3AccessKeyID,
		secretPendingS3SecretKey,
		secretPendingS3SessionToken,
	}
)

// syncStep is the Sync step of the onboarding wizard. It configures a Sync
// Profile through ctx.Sync and immediately runs the first sync upon connecting,
// surfacing clear success or failure feedback without ever blocking the user
// from skipping or moving on.
type syncStep struct {
	mu         sync.Mutex
	queue      []func()
	ctx        context.Context
	cancel     context.CancelFunc
	generation uint64

	// secrets seals every credential entered in the form or frozen behind a
	// plain-HTTP confirmation warning using AES-256-GCM under a per-run key.
	secrets *appsession.MemCredentialStore

	busy             bool
	phase            syncStepPhase
	lastErr          error
	deviceCode       appsync.DeviceCode
	selectedProvider string

	// Non-secret WebDAV form fields.
	webdavLoaded   bool
	webdavEndpoint string
	webdavAuthType string
	webdavUsername string

	// Non-secret S3 form fields.
	s3Loaded   bool
	s3Endpoint string
	s3Region   string
	s3Bucket   string
	s3Prefix   string

	// Non-secret frozen state awaiting explicit plain-HTTP confirmation.
	// Corresponding secrets live in secrets under secretPending* keys.
	insecurePrompt bool
	pendingKind    string
	pendingWebDAV  appsync.WebDAVSettings
	pendingS3      appsync.S3Settings

	scroll ui.ScrollState
}

func (*syncStep) Icon() string { return icons.Cloud }

func (*syncStep) Title(m locales.Messages) string { return m.OnboardingSyncTitle() }

func (*syncStep) Description(m locales.Messages) string { return m.OnboardingSyncDescription() }

func (s *syncStep) Body(c *ui.Context, ctx *Context) {
	s.flush()
	m := ctx.Locale
	t := c.Theme()

	ui.Column(c).FillWidth().MinHeight(0).Shrink(1).Gap(10).Children(func() {
		if ctx.Sync == nil {
			s.renderUnavailable(c, m, t)
			return
		}
		snapshot := ctx.Sync.Snapshot()
		if !snapshot.Connected {
			s.renderSetup(c, ctx, snapshot, m, t)
			return
		}
		s.renderConnected(c, ctx, snapshot, m, t)
	})
}

func (s *syncStep) renderUnavailable(c *ui.Context, m locales.Messages, t *ui.Theme) {
	ui.Text(c, m.SettingsSyncProblemNotConfigured()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	ui.Row(c).Gap(8).Shrink(0).Children(func() {
		kit.SecondaryButton(c, "", m.SettingsSyncConnect()).Disabled(true)
	})
}

func (s *syncStep) renderSetup(c *ui.Context, ctx *Context, snapshot appsync.Snapshot, m locales.Messages, t *ui.Theme) {
	provider := s.selectedProvider

	if s.insecurePrompt {
		// Lock inputs while the plain-HTTP confirmation is open so the
		// confirmed endpoint cannot change behind the warning.
		s.renderInsecurePrompt(c, ctx, provider, m, t)
		return
	}

	ui.Scroll(c).FillWidth().MinHeight(0).Shrink(1).TrackScroll(&s.scroll).Children(func() {
		ui.Column(c).FillWidth().Gap(10).Padding(0, 4, 4, 0).Children(func() {
			s.renderProviderSelector(c, ctx, provider, m)
			if provider == syncProviderNone {
				return
			}

			switch provider {
			case appsync.ProviderGoogleDrive:
				ui.Text(c, m.SettingsSyncGoogleHint()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
			case appsync.ProviderOneDrive:
				ui.Text(c, m.SettingsSyncOneDriveHint()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
			case appsync.ProviderWebDAV:
				ui.Text(c, m.SettingsSyncWebDAVHint()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
				s.renderWebDAVForm(c, snapshot, m, t)
			case appsync.ProviderS3:
				ui.Text(c, m.SettingsSyncS3Hint()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
				s.renderS3Form(c, snapshot, m, t)
			}

			s.renderDeviceCode(c, snapshot, m, t)
			s.renderMasterPasswordField(c, m)
			ui.Text(c, m.SettingsSyncMasterPasswordHint()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
			ui.Text(c, m.SettingsSyncSecurityNote()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
		})
	})

	if provider == syncProviderNone {
		return
	}

	// Keep the primary action and status pinned below the scrolling form so
	// they stay visible and clickable at every viewport height.
	ui.Column(c).FillWidth().Shrink(0).Gap(6).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if kit.SecondaryButton(c, "", m.SettingsSyncConnect()).Disabled(s.busy).Clicked() {
				s.startConnect(ctx.Sync, provider, ctx.Invalidate)
				c.Invalidate()
			}
		})
		s.renderStatus(c, snapshot, m, t)
	})
}

func (s *syncStep) renderConnected(c *ui.Context, ctx *Context, snapshot appsync.Snapshot, m locales.Messages, t *ui.Theme) {
	provider := appsync.NormalizeProvider(snapshot.Provider)

	ui.Scroll(c).FillWidth().MinHeight(0).Shrink(1).TrackScroll(&s.scroll).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Padding(0, 4, 4, 0).Children(func() {
			ui.Row(c).Gap(8).Children(func() {
				ui.Text(c, m.SettingsSyncProvider()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
				ui.Text(c, syncProviderName(provider, m)).FontSize(kit.M(c).Font.Caption)
			})
			if snapshot.Login != "" {
				ui.Text(c, m.SettingsSyncConnectedAs(snapshot.Login)).Bold()
			}
			if provider == appsync.ProviderWebDAV && snapshot.WebDAVEndpoint != "" {
				ui.Text(c, m.SettingsSyncWebDAVEndpointValue(snapshot.WebDAVEndpoint)).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
			}
			if provider == appsync.ProviderS3 {
				if snapshot.S3Endpoint != "" {
					ui.Text(c, m.SettingsSyncS3EndpointValue(snapshot.S3Endpoint)).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
				}
				if snapshot.S3Region != "" || snapshot.S3Bucket != "" {
					ui.Row(c).Gap(8).Children(func() {
						if snapshot.S3Region != "" {
							ui.Text(c, m.SettingsSyncS3Region()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
							ui.Text(c, snapshot.S3Region).FontSize(kit.M(c).Font.Caption)
						}
						if snapshot.S3Bucket != "" {
							ui.Text(c, m.SettingsSyncS3Bucket()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
							ui.Text(c, snapshot.S3Bucket).FontSize(kit.M(c).Font.Caption)
						}
					})
				}
			}
			if !snapshot.HasPassword {
				ui.Text(c, m.SettingsSyncNeedsPassword()).FontSize(kit.M(c).Font.Caption).TextColor(uitheme.WarningText(t))
				s.renderMasterPasswordField(c, m)
			}
		})
	})

	ui.Column(c).FillWidth().Shrink(0).Gap(6).Children(func() {
		s.renderStatus(c, snapshot, m, t)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if kit.SecondaryButton(c, "", m.SettingsSyncSyncNow()).Disabled(s.busy).Clicked() {
				s.startSyncNow(ctx.Sync, ctx.Invalidate)
				c.Invalidate()
			}
		})
	})
}

func (s *syncStep) renderProviderSelector(c *ui.Context, ctx *Context, provider string, m locales.Messages) {
	values := []string{
		syncProviderNone,
		appsync.ProviderGitHub,
		appsync.ProviderGoogleDrive,
		appsync.ProviderOneDrive,
		appsync.ProviderWebDAV,
		appsync.ProviderS3,
	}
	names := []string{
		m.VaultNone(),
		m.SettingsSyncProviderGitHub(),
		m.SettingsSyncProviderGoogleDrive(),
		m.SettingsSyncProviderOneDrive(),
		m.SettingsSyncProviderWebDAV(),
		m.SettingsSyncProviderS3(),
	}
	selected := names[syncIndexOf(values, provider)]
	kit.FormRow(c, m.SettingsSyncProvider(), func() {
		if ui.Select(c, &selected, names).FillWidth().Disabled(s.busy).Changed() {
			next := values[syncIndexOf(names, selected)]
			s.selectedProvider = next
			if next == syncProviderNone {
				s.phase = syncPhaseIdle
				s.lastErr = nil
				s.deviceCode = appsync.DeviceCode{}
				s.insecurePrompt = false
				s.clearAllSecrets()
				s.resetProviderForms()
			} else {
				s.startSetProvider(ctx.Sync, next, ctx.Invalidate)
			}
			c.Invalidate()
		}
	})
}

func (s *syncStep) renderWebDAVForm(c *ui.Context, snapshot appsync.Snapshot, m locales.Messages, t *ui.Theme) {
	if !s.webdavLoaded {
		s.webdavEndpoint = snapshot.WebDAVEndpoint
		s.webdavAuthType = domainsync.NormalizeWebDAVAuthType(snapshot.WebDAVAuthType)
		s.webdavUsername = snapshot.WebDAVUsername
		s.webdavLoaded = true
	}

	kit.FormRow(c, m.SettingsSyncWebDAVEndpoint(), func() {
		endpoint := s.webdavEndpoint
		if ui.TextInput(c, &endpoint).FillWidth().Disabled(s.busy).Changed() {
			s.webdavEndpoint = endpoint
		}
	})

	authValues := []string{
		domainsync.WebDAVAuthBasic,
		domainsync.WebDAVAuthDigest,
		domainsync.WebDAVAuthBearer,
	}
	authLabels := []string{
		m.SettingsSyncWebDAVAuthBasic(),
		m.SettingsSyncWebDAVAuthDigest(),
		m.SettingsSyncWebDAVAuthBearer(),
	}
	authType := domainsync.NormalizeWebDAVAuthType(s.webdavAuthType)
	selected := authLabels[syncIndexOf(authValues, authType)]
	kit.FormRow(c, m.SettingsSyncWebDAVAuth(), func() {
		if ui.Select(c, &selected, authLabels).FillWidth().Disabled(s.busy).Changed() {
			next := authValues[syncIndexOf(authLabels, selected)]
			s.webdavAuthType = next
			if next == domainsync.WebDAVAuthBearer {
				s.dropSecret(secretWebDAVPassword)
			} else {
				s.dropSecret(secretWebDAVToken)
			}
			c.Invalidate()
		}
	})

	if authType == domainsync.WebDAVAuthBearer {
		kit.FormRow(c, m.SettingsSyncWebDAVToken(), func() {
			token := s.secret(secretWebDAVToken)
			if ui.TextInput(c, &token).Password().FillWidth().Disabled(s.busy).Changed() {
				s.setSecret(secretWebDAVToken, token)
			}
		})
	} else {
		kit.FormRow(c, m.SettingsSyncWebDAVUsername(), func() {
			username := s.webdavUsername
			if ui.TextInput(c, &username).FillWidth().Disabled(s.busy).Changed() {
				s.webdavUsername = username
			}
		})
		kit.FormRow(c, m.SettingsSyncWebDAVPassword(), func() {
			password := s.secret(secretWebDAVPassword)
			if ui.TextInput(c, &password).Password().FillWidth().Disabled(s.busy).Changed() {
				s.setSecret(secretWebDAVPassword, password)
			}
		})
	}

	if appsync.EndpointIsInsecure(s.webdavEndpoint) {
		ui.Column(c).FillWidth().Padding(10).Gap(4).Background(t.Background).Border(1, t.Warning).Children(func() {
			ui.Text(c, m.SettingsSyncWebDAVInsecureWarning()).FontSize(kit.M(c).Font.Caption).TextColor(uitheme.WarningText(t))
		})
	}
}

func (s *syncStep) renderS3Form(c *ui.Context, snapshot appsync.Snapshot, m locales.Messages, t *ui.Theme) {
	if !s.s3Loaded {
		s.s3Endpoint = snapshot.S3Endpoint
		s.s3Region = snapshot.S3Region
		s.s3Bucket = snapshot.S3Bucket
		s.s3Prefix = snapshot.S3Prefix
		s.s3Loaded = true
	}

	kit.FormRow(c, m.SettingsSyncS3Endpoint(), func() {
		endpoint := s.s3Endpoint
		if ui.TextInput(c, &endpoint).FillWidth().Disabled(s.busy).Changed() {
			s.s3Endpoint = endpoint
		}
	})
	kit.FormRow(c, m.SettingsSyncS3Region(), func() {
		region := s.s3Region
		if ui.TextInput(c, &region).FillWidth().Disabled(s.busy).Changed() {
			s.s3Region = region
		}
	})
	kit.FormRow(c, m.SettingsSyncS3Bucket(), func() {
		bucket := s.s3Bucket
		if ui.TextInput(c, &bucket).FillWidth().Disabled(s.busy).Changed() {
			s.s3Bucket = bucket
		}
	})
	kit.FormRow(c, m.SettingsSyncS3Prefix(), func() {
		prefix := s.s3Prefix
		if ui.TextInput(c, &prefix).FillWidth().Disabled(s.busy).Changed() {
			s.s3Prefix = prefix
		}
	})
	kit.FormRow(c, m.SettingsSyncS3AccessKeyID(), func() {
		accessKeyID := s.secret(secretS3AccessKeyID)
		if ui.TextInput(c, &accessKeyID).FillWidth().Disabled(s.busy).Changed() {
			s.setSecret(secretS3AccessKeyID, accessKeyID)
		}
	})
	kit.FormRow(c, m.SettingsSyncS3SecretAccessKey(), func() {
		secretKey := s.secret(secretS3SecretAccessKey)
		if ui.TextInput(c, &secretKey).Password().FillWidth().Disabled(s.busy).Changed() {
			s.setSecret(secretS3SecretAccessKey, secretKey)
		}
	})
	kit.FormRow(c, m.SettingsSyncS3SessionToken(), func() {
		sessionToken := s.secret(secretS3SessionToken)
		if ui.TextInput(c, &sessionToken).Password().FillWidth().Disabled(s.busy).Changed() {
			s.setSecret(secretS3SessionToken, sessionToken)
		}
	})

	if appsync.EndpointIsInsecure(s.s3Endpoint) {
		ui.Column(c).FillWidth().Padding(10).Gap(4).Background(t.Background).Border(1, t.Warning).Children(func() {
			ui.Text(c, m.SettingsSyncS3InsecureWarning()).FontSize(kit.M(c).Font.Caption).TextColor(uitheme.WarningText(t))
		})
	}
}

func (s *syncStep) renderInsecurePrompt(c *ui.Context, ctx *Context, provider string, m locales.Messages, t *ui.Theme) {
	endpoint := s.pendingWebDAV.Endpoint
	warning := m.SettingsSyncWebDAVInsecureWarning()
	endpointText := ""
	if s.pendingKind == syncPendingS3 || provider == appsync.ProviderS3 {
		endpoint = s.pendingS3.Endpoint
		warning = m.SettingsSyncS3InsecureWarning()
		if endpoint != "" {
			endpointText = m.SettingsSyncS3EndpointValue(endpoint)
		}
	} else if endpoint != "" {
		endpointText = m.SettingsSyncWebDAVEndpointValue(endpoint)
	}

	ui.Column(c).FillWidth().Padding(10).Gap(8).Background(t.Background).Border(1, t.Danger).Children(func() {
		if endpointText != "" {
			ui.Text(c, endpointText).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
		}
		ui.Text(c, warning).FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if kit.SecondaryButton(c, "", m.SettingsSyncWebDAVInsecureConfirm()).Disabled(s.busy).Clicked() {
				s.confirmInsecure(ctx.Sync, ctx.Invalidate)
				c.Invalidate()
			}
			if kit.SecondaryButton(c, "", m.SettingsCancel()).Disabled(s.busy).Clicked() {
				s.cancelInsecure()
				c.Invalidate()
			}
		})
	})
}

func (s *syncStep) renderDeviceCode(c *ui.Context, snapshot appsync.Snapshot, m locales.Messages, t *ui.Theme) {
	code := snapshot.DeviceCode
	if code.UserCode == "" {
		code = s.deviceCode
	}
	if code.UserCode == "" {
		return
	}
	ui.Column(c).FillWidth().Padding(10).Gap(4).Background(t.Background).Border(1, t.Border).Children(func() {
		ui.Text(c, m.SettingsSyncDeviceCode()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
		ui.Text(c, code.UserCode).FontSize(kit.M(c).Font.Title).Bold()
		if code.VerificationURI != "" {
			ui.Text(c, m.SettingsSyncDeviceCodeHint(code.VerificationURI)).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
		}
	})
}

func (s *syncStep) renderMasterPasswordField(c *ui.Context, m locales.Messages) {
	kit.FormRow(c, m.SettingsSyncMasterPassword(), func() {
		password := s.secret(secretMasterPassword)
		if ui.TextInput(c, &password).Password().FillWidth().Disabled(s.busy).Changed() {
			s.setSecret(secretMasterPassword, password)
		}
	})
}

func (s *syncStep) renderStatus(c *ui.Context, snapshot appsync.Snapshot, m locales.Messages, t *ui.Theme) {
	provider := appsync.NormalizeProvider(snapshot.Provider)

	if s.busy {
		if s.phase == syncPhaseSyncing || snapshot.Status == appsync.StatusSyncing {
			ui.Text(c, m.SettingsSyncStatusSyncing()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
			return
		}
		if s.phase == syncPhaseConnecting || snapshot.Status == appsync.StatusAuthorizing {
			ui.Text(c, m.SettingsSyncStatusAuthorizing()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
			return
		}
		return
	}

	if s.phase == syncPhaseFailed {
		ui.Text(c, m.SettingsSyncStatusFailed()).FontSize(kit.M(c).Font.Footnote).Bold().TextColor(uitheme.DangerText(t))
		detail := syncStepProblemDetail(m, provider, snapshot.Problem, s.lastErr)
		ui.Text(c, detail).FontSize(kit.M(c).Font.Caption).TextColor(uitheme.DangerText(t))
		return
	}

	if s.lastErr != nil {
		detail := syncStepProblemDetail(m, provider, snapshot.Problem, s.lastErr)
		ui.Text(c, detail).FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
		return
	}

	if s.phase == syncPhaseSynced || snapshot.Status == appsync.StatusSynced {
		ui.Text(c, m.SettingsSyncStatusSynced()).FontSize(kit.M(c).Font.Footnote).Bold().TextColor(uitheme.SuccessText(t))
		if snapshot.LastSyncedAt > 0 {
			ui.Text(c, m.SettingsSyncLastSynced(formatSyncTime(snapshot.LastSyncedAt))).
				FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
		}
		return
	}

	if snapshot.Problem != appsync.ProblemNone && snapshot.Problem != appsync.ProblemNotConfigured {
		if text := syncProblemTextFor(m, provider, snapshot.Problem); text != "" {
			ui.Text(c, text).FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
			return
		}
	}

	if status := syncStatusText(m, snapshot.Status); status != "" {
		ui.Text(c, status).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	}
}

func (s *syncStep) startSetProvider(syncPort Sync, provider string, invalidate func()) {
	if syncPort == nil || s.busy {
		return
	}
	s.busy = true
	s.phase = syncPhaseIdle
	s.lastErr = nil
	s.deviceCode = appsync.DeviceCode{}
	s.insecurePrompt = false
	s.clearAllSecrets()
	s.resetProviderForms()

	ctx, gen := s.workerContext()
	go func() {
		err := syncPort.SetProvider(ctx, provider)
		s.postGen(gen, invalidate, func() {
			s.busy = false
			if err != nil {
				s.lastErr = err
			}
		})
	}()
}

func (s *syncStep) startConnect(syncPort Sync, provider string, invalidate func()) {
	if syncPort == nil || s.busy {
		return
	}
	password := s.secret(secretMasterPassword)
	if password == "" {
		s.lastErr = appsync.ErrPasswordRequired
		return
	}

	switch provider {
	case appsync.ProviderWebDAV:
		s.startConnectWebDAV(syncPort, password, invalidate)
	case appsync.ProviderS3:
		s.startConnectS3(syncPort, password, invalidate)
	default:
		s.busy = true
		s.phase = syncPhaseConnecting
		s.lastErr = nil
		s.deviceCode = appsync.DeviceCode{}
		ctx, gen := s.workerContext()
		s.runConnectAndSync(ctx, gen, syncPort, invalidate, func(ctx context.Context) error {
			return syncPort.Connect(ctx, password, func(code appsync.DeviceCode) {
				s.postGen(gen, invalidate, func() {
					s.deviceCode = code
				})
			})
		})
	}
}

func (s *syncStep) startConnectWebDAV(syncPort Sync, password string, invalidate func()) {
	authType := domainsync.NormalizeWebDAVAuthType(s.webdavAuthType)
	endpoint := strings.TrimSpace(s.webdavEndpoint)
	username := strings.TrimSpace(s.webdavUsername)
	davPassword := ""
	davToken := ""
	valid := endpoint != ""
	if authType == domainsync.WebDAVAuthBearer {
		davToken = s.secret(secretWebDAVToken)
		valid = valid && davToken != ""
	} else {
		davPassword = s.secret(secretWebDAVPassword)
		valid = valid && username != "" && davPassword != ""
	}
	if !valid {
		s.lastErr = appsync.ErrInvalidEndpoint
		return
	}

	settings := appsync.WebDAVSettings{
		Endpoint: endpoint,
		AuthType: authType,
		Username: username,
		Password: davPassword,
		Token:    davToken,
	}

	// Freeze non-secret settings on the struct and seal the corresponding
	// credentials in MemCredentialStore in case plain-HTTP confirmation is needed.
	s.pendingKind = syncPendingWebDAV
	s.pendingWebDAV = appsync.WebDAVSettings{
		Endpoint: endpoint,
		AuthType: authType,
		Username: username,
	}
	s.pendingS3 = appsync.S3Settings{}
	s.setSecret(secretPendingMasterPassword, password)
	s.setSecret(secretPendingWebDAVPassword, davPassword)
	s.setSecret(secretPendingWebDAVToken, davToken)

	s.busy = true
	s.phase = syncPhaseConnecting
	s.lastErr = nil
	ctx, gen := s.workerContext()
	// Pass password directly to ConnectWebDAV rather than calling SetPassword
	// ahead of time so an unconfirmed plain-HTTP endpoint never stores the
	// master password in the sync service.
	s.runConnectAndSync(ctx, gen, syncPort, invalidate, func(ctx context.Context) error {
		return syncPort.ConnectWebDAV(ctx, password, settings, false)
	})
}

func (s *syncStep) startConnectS3(syncPort Sync, password string, invalidate func()) {
	endpoint := strings.TrimSpace(s.s3Endpoint)
	region := strings.TrimSpace(s.s3Region)
	bucket := strings.TrimSpace(s.s3Bucket)
	prefix := strings.TrimSpace(s.s3Prefix)
	accessKeyID := strings.TrimSpace(s.secret(secretS3AccessKeyID))
	secretAccessKey := s.secret(secretS3SecretAccessKey)
	sessionToken := strings.TrimSpace(s.secret(secretS3SessionToken))

	if endpoint == "" || region == "" || bucket == "" || accessKeyID == "" || secretAccessKey == "" {
		s.lastErr = appsync.ErrInvalidEndpoint
		return
	}

	settings := appsync.S3Settings{
		Endpoint:        endpoint,
		Region:          region,
		Bucket:          bucket,
		Prefix:          prefix,
		AccessKeyID:     accessKeyID,
		SecretAccessKey: secretAccessKey,
		SessionToken:    sessionToken,
	}

	s.pendingKind = syncPendingS3
	s.pendingS3 = appsync.S3Settings{
		Endpoint: endpoint,
		Region:   region,
		Bucket:   bucket,
		Prefix:   prefix,
	}
	s.pendingWebDAV = appsync.WebDAVSettings{}
	s.setSecret(secretPendingMasterPassword, password)
	s.setSecret(secretPendingS3AccessKeyID, accessKeyID)
	s.setSecret(secretPendingS3SecretKey, secretAccessKey)
	s.setSecret(secretPendingS3SessionToken, sessionToken)

	s.busy = true
	s.phase = syncPhaseConnecting
	s.lastErr = nil
	ctx, gen := s.workerContext()
	// Pass password directly to ConnectS3 rather than calling SetPassword
	// ahead of time so an unconfirmed plain-HTTP endpoint never stores the
	// master password in the sync service.
	s.runConnectAndSync(ctx, gen, syncPort, invalidate, func(ctx context.Context) error {
		return syncPort.ConnectS3(ctx, password, settings, false)
	})
}

func (s *syncStep) confirmInsecure(syncPort Sync, invalidate func()) {
	if syncPort == nil || s.busy {
		return
	}
	password := s.secret(secretPendingMasterPassword)
	kind := s.pendingKind
	s.insecurePrompt = false

	if kind == syncPendingS3 {
		settings := s.pendingS3
		settings.AccessKeyID = s.secret(secretPendingS3AccessKeyID)
		settings.SecretAccessKey = s.secret(secretPendingS3SecretKey)
		settings.SessionToken = s.secret(secretPendingS3SessionToken)
		if settings.Endpoint == "" || password == "" {
			s.clearPendingState()
			s.clearPendingSecrets()
			s.lastErr = appsync.ErrPasswordRequired
			return
		}
		s.busy = true
		s.phase = syncPhaseConnecting
		s.lastErr = nil
		ctx, gen := s.workerContext()
		s.runConnectAndSync(ctx, gen, syncPort, invalidate, func(ctx context.Context) error {
			return syncPort.ConnectS3(ctx, password, settings, true)
		})
		return
	}

	settings := s.pendingWebDAV
	settings.Password = s.secret(secretPendingWebDAVPassword)
	settings.Token = s.secret(secretPendingWebDAVToken)
	if settings.Endpoint == "" || password == "" {
		s.clearPendingState()
		s.clearPendingSecrets()
		s.lastErr = appsync.ErrPasswordRequired
		return
	}
	s.busy = true
	s.phase = syncPhaseConnecting
	s.lastErr = nil
	ctx, gen := s.workerContext()
	s.runConnectAndSync(ctx, gen, syncPort, invalidate, func(ctx context.Context) error {
		return syncPort.ConnectWebDAV(ctx, password, settings, true)
	})
}

func (s *syncStep) cancelInsecure() {
	s.insecurePrompt = false
	s.lastErr = nil
	s.clearPendingState()
	s.clearAllSecrets()
}

func (s *syncStep) runConnectAndSync(ctx context.Context, gen uint64, syncPort Sync, invalidate func(), connect func(context.Context) error) {
	go func() {
		err := connect(ctx)
		if errors.Is(err, appsync.ErrInsecureEndpoint) {
			s.postGen(gen, invalidate, func() {
				s.busy = false
				s.phase = syncPhaseIdle
				s.lastErr = err
				s.deviceCode = appsync.DeviceCode{}
				s.insecurePrompt = true
			})
			return
		}
		if err != nil {
			s.clearPendingSecrets()
			s.postGen(gen, invalidate, func() {
				s.busy = false
				s.phase = syncPhaseIdle
				s.lastErr = err
				s.deviceCode = appsync.DeviceCode{}
				s.clearPendingState()
			})
			return
		}

		// Connect succeeded: drop every entered and pending credential right
		// away before starting the immediate first sync.
		s.clearAllSecrets()
		s.postGen(gen, invalidate, func() {
			s.phase = syncPhaseSyncing
			s.lastErr = nil
			s.deviceCode = appsync.DeviceCode{}
			s.clearPendingState()
		})

		_, syncErr := syncPort.Sync(ctx, appsync.TriggerManual)
		s.postGen(gen, invalidate, func() {
			s.busy = false
			if syncErr != nil {
				s.phase = syncPhaseFailed
				s.lastErr = syncErr
				return
			}
			s.phase = syncPhaseSynced
			s.lastErr = nil
		})
	}()
}

func (s *syncStep) startSyncNow(syncPort Sync, invalidate func()) {
	if syncPort == nil || s.busy {
		return
	}
	password := s.secret(secretMasterPassword)
	s.busy = true
	s.phase = syncPhaseSyncing
	s.lastErr = nil

	ctx, gen := s.workerContext()
	go func() {
		var err error
		if password != "" {
			err = syncPort.SetPassword(password)
			if err == nil {
				s.dropSecret(secretMasterPassword)
			}
		}
		if err == nil {
			_, err = syncPort.Sync(ctx, appsync.TriggerManual)
		}
		s.postGen(gen, invalidate, func() {
			s.busy = false
			if err != nil {
				s.phase = syncPhaseFailed
				s.lastErr = err
				return
			}
			s.phase = syncPhaseSynced
			s.lastErr = nil
		})
	}()
}

// Close cancels any in-flight sync work and wipes the encrypted credential
// store so entered secrets never outlive the wizard.
func (s *syncStep) Close() {
	s.mu.Lock()
	s.generation++
	cancel := s.cancel
	s.cancel = nil
	s.ctx = nil
	store := s.secrets
	s.secrets = nil
	s.queue = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if store != nil {
		store.Wipe()
	}
	s.clearPendingState()
	s.insecurePrompt = false
	s.deviceCode = appsync.DeviceCode{}
	s.selectedProvider = syncProviderNone
	s.busy = false
}

func (s *syncStep) workerContext() (context.Context, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
	return s.ctx, s.generation
}

func (s *syncStep) flush() {
	s.mu.Lock()
	queue := s.queue
	s.queue = nil
	s.mu.Unlock()
	for _, fn := range queue {
		fn()
	}
}

func (s *syncStep) postGen(gen uint64, invalidate func(), fn func()) {
	s.mu.Lock()
	if s.generation != gen {
		s.mu.Unlock()
		return
	}
	s.queue = append(s.queue, fn)
	s.mu.Unlock()
	if invalidate != nil {
		invalidate()
	}
}

func (s *syncStep) ensureSecrets() *appsession.MemCredentialStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.secrets == nil {
		if store, err := appsession.NewMemCredentialStore(); err == nil {
			s.secrets = store
		}
	}
	return s.secrets
}

func (s *syncStep) secret(key string) string {
	s.mu.Lock()
	store := s.secrets
	s.mu.Unlock()
	if store == nil {
		return ""
	}
	val, _ := store.Get(key)
	return val
}

func (s *syncStep) setSecret(key, value string) {
	store := s.ensureSecrets()
	if store == nil {
		return
	}
	_ = store.Set(key, value)
}

func (s *syncStep) dropSecret(key string) {
	s.mu.Lock()
	store := s.secrets
	s.mu.Unlock()
	if store == nil {
		return
	}
	store.Drop(key)
}

func (s *syncStep) clearPendingSecrets() {
	s.mu.Lock()
	store := s.secrets
	s.mu.Unlock()
	if store == nil {
		return
	}
	for _, key := range syncPendingSecretKeys {
		store.Drop(key)
	}
}

func (s *syncStep) clearAllSecrets() {
	s.mu.Lock()
	store := s.secrets
	s.mu.Unlock()
	if store == nil {
		return
	}
	for _, key := range syncFormSecretKeys {
		store.Drop(key)
	}
	for _, key := range syncPendingSecretKeys {
		store.Drop(key)
	}
}

func (s *syncStep) clearPendingState() {
	s.pendingKind = ""
	s.pendingWebDAV = appsync.WebDAVSettings{}
	s.pendingS3 = appsync.S3Settings{}
}

func (s *syncStep) resetProviderForms() {
	s.webdavLoaded = false
	s.webdavEndpoint = ""
	s.webdavAuthType = ""
	s.webdavUsername = ""
	s.s3Loaded = false
	s.s3Endpoint = ""
	s.s3Region = ""
	s.s3Bucket = ""
	s.s3Prefix = ""
	s.clearPendingState()
}

func syncProviderName(provider string, m locales.Messages) string {
	switch appsync.NormalizeProvider(provider) {
	case appsync.ProviderGoogleDrive:
		return m.SettingsSyncProviderGoogleDrive()
	case appsync.ProviderOneDrive:
		return m.SettingsSyncProviderOneDrive()
	case appsync.ProviderWebDAV:
		return m.SettingsSyncProviderWebDAV()
	case appsync.ProviderS3:
		return m.SettingsSyncProviderS3()
	default:
		return m.SettingsSyncProviderGitHub()
	}
}

func syncStatusText(m locales.Messages, status appsync.Status) string {
	switch status {
	case appsync.StatusAuthorizing:
		return m.SettingsSyncStatusAuthorizing()
	case appsync.StatusSyncing:
		return m.SettingsSyncStatusSyncing()
	case appsync.StatusSynced:
		return m.SettingsSyncStatusSynced()
	case appsync.StatusFailed:
		return m.SettingsSyncStatusFailed()
	case appsync.StatusNeedsPassword:
		return m.SettingsSyncStatusNeedsPassword()
	case appsync.StatusConflict:
		return m.SettingsSyncStatusConflict()
	default:
		return ""
	}
}

func syncStepProblemDetail(m locales.Messages, provider string, snapshotProblem appsync.Problem, err error) string {
	problem := appsync.ProblemNone
	if err != nil {
		problem = syncProblemForError(err)
	}
	if problem == appsync.ProblemNone && snapshotProblem != appsync.ProblemNotConfigured {
		problem = snapshotProblem
	}
	if text := syncProblemTextFor(m, provider, problem); text != "" {
		return text
	}
	return m.SettingsSyncOperationFailed()
}

func syncProblemTextFor(m locales.Messages, provider string, problem appsync.Problem) string {
	if provider == appsync.ProviderS3 {
		switch problem {
		case appsync.ProblemCredentials:
			return m.SettingsSyncS3ProblemCredentials()
		case appsync.ProblemForbidden:
			return m.SettingsSyncS3ProblemForbidden()
		case appsync.ProblemInvalidEndpoint:
			return m.SettingsSyncS3ProblemInvalidEndpoint()
		case appsync.ProblemInsecureEndpoint:
			return m.SettingsSyncS3ProblemInsecureEndpoint()
		case appsync.ProblemWrongRegion:
			return m.SettingsSyncS3ProblemWrongRegion()
		}
	}
	switch problem {
	case appsync.ProblemEmptyVault:
		return m.SettingsSyncProblemEmptyVault()
	case appsync.ProblemConflict:
		return m.SettingsSyncProblemConflict()
	case appsync.ProblemReauthorization:
		return m.SettingsSyncProblemReauthorization()
	case appsync.ProblemCredentials:
		return m.SettingsSyncProblemCredentials()
	case appsync.ProblemForbidden:
		return m.SettingsSyncProblemForbidden()
	case appsync.ProblemTLS:
		return m.SettingsSyncProblemTLS()
	case appsync.ProblemInvalidEndpoint:
		return m.SettingsSyncProblemInvalidEndpoint()
	case appsync.ProblemInsecureEndpoint:
		return m.SettingsSyncProblemInsecureEndpoint()
	case appsync.ProblemRedirect:
		return m.SettingsSyncProblemRedirect()
	case appsync.ProblemWrongRegion:
		return m.SettingsSyncProblemWrongRegion()
	case appsync.ProblemWrongPassword:
		return m.SettingsSyncProblemWrongPassword()
	case appsync.ProblemCorrupt:
		return m.SettingsSyncProblemCorrupt()
	case appsync.ProblemUnauthorized:
		return m.SettingsSyncProblemUnauthorized()
	case appsync.ProblemRateLimited:
		return m.SettingsSyncProblemRateLimited()
	case appsync.ProblemNetwork:
		return m.SettingsSyncProblemNetwork()
	case appsync.ProblemAuthorization:
		return m.SettingsSyncProblemAuthorization()
	case appsync.ProblemNotConfigured:
		return m.SettingsSyncProblemNotConfigured()
	case appsync.ProblemPasswordRequired:
		return m.SettingsSyncProblemPasswordRequired()
	case appsync.ProblemAlreadyInProgress:
		return m.SettingsSyncProblemAlreadyInProgress()
	case appsync.ProblemLocal:
		return m.SettingsSyncProblemLocal()
	case appsync.ProblemUnsupported:
		return m.SettingsSyncProblemUnsupported()
	case appsync.ProblemShrinkGuard:
		return m.SettingsSyncProblemShrinkGuard()
	case appsync.ProblemTombstoneGuard:
		return m.SettingsSyncProblemTombstoneGuard()
	case appsync.ProblemBackup:
		return m.SettingsSyncProblemBackup()
	case appsync.ProblemConvergentMigration:
		return m.SettingsSyncProblemConvergentMigration()
	case appsync.ProblemConvergentConflictChanged:
		return m.SettingsSyncProblemConvergentConflictChanged()
	case appsync.ProblemConvergentDivergence:
		return m.SettingsSyncProblemConvergentDivergence()
	case appsync.ProblemConvergentCorrupt:
		return m.SettingsSyncProblemConvergentCorrupt()
	case appsync.ProblemConvergentPaused:
		return m.SettingsSyncProblemConvergentPaused()
	default:
		return ""
	}
}

func syncProblemForError(err error) appsync.Problem {
	switch {
	case errors.Is(err, appsync.ErrEmptyVault):
		return appsync.ProblemEmptyVault
	case errors.Is(err, appsync.ErrAlreadyInProgress):
		return appsync.ProblemAlreadyInProgress
	case errors.Is(err, appsync.ErrPasswordRequired):
		return appsync.ProblemPasswordRequired
	case errors.Is(err, appsync.ErrNotConfigured):
		return appsync.ProblemNotConfigured
	case errors.Is(err, appsync.ErrConflict):
		return appsync.ProblemConflict
	case errors.Is(err, appsync.ErrShrinkGuard):
		return appsync.ProblemShrinkGuard
	case errors.Is(err, appsync.ErrTombstoneGuard):
		return appsync.ProblemTombstoneGuard
	case errors.Is(err, appsync.ErrBackupUnavailable):
		return appsync.ProblemBackup
	case errors.Is(err, appsync.ErrWrongPassword):
		return appsync.ProblemWrongPassword
	case errors.Is(err, appsync.ErrRemoteCorrupt):
		return appsync.ProblemCorrupt
	case errors.Is(err, appsync.ErrUnsupportedVersion):
		return appsync.ProblemUnsupported
	case errors.Is(err, appsync.ErrReauthorizationRequired):
		return appsync.ProblemReauthorization
	case errors.Is(err, appsync.ErrCredentialsRejected):
		return appsync.ProblemCredentials
	case errors.Is(err, appsync.ErrForbidden):
		return appsync.ProblemForbidden
	case errors.Is(err, appsync.ErrTLS):
		return appsync.ProblemTLS
	case errors.Is(err, appsync.ErrInvalidEndpoint):
		return appsync.ProblemInvalidEndpoint
	case errors.Is(err, appsync.ErrInsecureEndpoint):
		return appsync.ProblemInsecureEndpoint
	case errors.Is(err, appsync.ErrRedirectRefused):
		return appsync.ProblemRedirect
	case errors.Is(err, appsync.ErrWrongRegion):
		return appsync.ProblemWrongRegion
	case errors.Is(err, appsync.ErrUnauthorized):
		return appsync.ProblemUnauthorized
	case errors.Is(err, appsync.ErrRateLimited):
		return appsync.ProblemRateLimited
	case errors.Is(err, appsync.ErrNetwork):
		return appsync.ProblemNetwork
	case errors.Is(err, appsync.ErrConvergentConflictChanged):
		return appsync.ProblemConvergentConflictChanged
	case errors.Is(err, appsync.ErrConvergentMigration):
		return appsync.ProblemConvergentMigration
	case errors.Is(err, appsync.ErrConvergentDivergence):
		return appsync.ProblemConvergentDivergence
	case errors.Is(err, appsync.ErrConvergentCorrupt):
		return appsync.ProblemConvergentCorrupt
	case errors.Is(err, appsync.ErrConvergentPaused):
		return appsync.ProblemConvergentPaused
	case errors.Is(err, appsync.ErrAuthorizationDenied), errors.Is(err, appsync.ErrDeviceCodeExpired),
		errors.Is(err, appsync.ErrAuthorizationPending), errors.Is(err, appsync.ErrSlowDown),
		errors.Is(err, appsync.ErrAuthorizationTimeout), errors.Is(err, appsync.ErrAuthorizationState),
		errors.Is(err, appsync.ErrBrowserUnavailable):
		return appsync.ProblemAuthorization
	default:
		return appsync.ProblemNone
	}
}

func formatSyncTime(milliseconds int64) string {
	return time.UnixMilli(milliseconds).Local().Format("2006-01-02 15:04")
}

func syncIndexOf(values []string, target string) int {
	for i, value := range values {
		if value == target {
			return i
		}
	}
	return 0
}
