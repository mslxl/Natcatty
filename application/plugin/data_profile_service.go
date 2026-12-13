package plugin

import (
	"context"
	"errors"
	"sort"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// DataProfileView is the guest-visible projection of one data profile. It
// carries non-secret fields and opaque secret references only; a plaintext
// secret value never appears here or in any service response.
type DataProfileView struct {
	ID       string                      `json:"id"`
	Provider string                      `json:"provider"`
	Label    string                      `json:"label"`
	Mode     domainplugin.DataAccessMode `json:"mode"`
	ViaHost  string                      `json:"via_host,omitempty"`
	Fields   map[string]string           `json:"fields,omitempty"`
	// SecretRefs are opaque Vault references. They are returned so the owner
	// can display which secret fields are configured; the values are not.
	SecretRefs map[string]string `json:"secret_refs,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// DataProfileLeaseView is one short-lived secret lease issued by resolve. It
// carries a handle and an expiry, never a value or a reference.
type DataProfileLeaseView struct {
	Handle    Handle    `json:"handle"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DataProfileResolutionView is the resolve result: the profile projection, its
// declared non-secret fields, and one lease per declared secret field. The
// profile projection never carries secret references on this path.
type DataProfileResolutionView struct {
	Profile DataProfileView                 `json:"profile"`
	Fields  map[string]string               `json:"fields,omitempty"`
	Leases  map[string]DataProfileLeaseView `json:"leases,omitempty"`
}

func newDataProfileView(record domainplugin.DataProfile) DataProfileView {
	return DataProfileView{
		ID: record.ID, Provider: record.Provider, Label: record.Label,
		Mode: record.Mode, ViaHost: record.ViaHost,
		Fields: copyDataFields(record.Fields), SecretRefs: copyDataFields(record.SecretRefs),
		CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
	}
}

// dataProfileServiceError maps the profile port's typed failures onto the
// closed host-service response vocabulary. It never adds payload content to a
// message: validation errors name a field and a rule, never a secret value.
func dataProfileServiceError(service, method string,
	permission domainplugin.Permission, err error) *ServiceError {

	if err == nil {
		return nil
	}
	var existing *ServiceError
	if errors.As(err, &existing) {
		return existing
	}
	code := ServiceCodeFault
	var failure *workspaceFailure
	var validation *domainplugin.ValidationError
	var dataErr *DataError
	message := err.Error()
	switch {
	case errors.As(err, &failure):
		code = failure.Code
		if failure.Problem != "" {
			message = failure.Problem
		}
	case errors.Is(err, ErrDataProfileNotFound), errors.Is(err, ErrDataSecretNotFound):
		code = ServiceCodeNotFound
	case errors.Is(err, ErrDataUnavailable):
		code = ServiceCodeFault
	case errors.As(err, &validation):
		code = ServiceCodeInvalid
	case errors.As(err, &dataErr):
		code = dataErrorServiceCode(dataErr.Kind)
	}
	return &ServiceError{
		Service: service, Method: method, Code: code,
		Permission: permission, Message: message, Cause: err,
	}
}

func dataErrorServiceCode(kind DataErrorKind) string {
	switch kind {
	case DataErrorInvalid:
		return ServiceCodeInvalid
	case DataErrorDenied:
		return ServiceCodeDenied
	case DataErrorNotFound:
		return ServiceCodeNotFound
	case DataErrorConflict:
		return ServiceCodeConflict
	case DataErrorLimit:
		return ServiceCodeLimit
	default:
		return ServiceCodeFault
	}
}

// dataProfilesPort returns the configured profile port, or nil when the host
// composition did not attach one.
func (s *ServiceSession) dataProfilesPort() DataProfileService {
	if s == nil || s.host == nil {
		return nil
	}
	return s.host.dataProfiles
}

// failDataProfiles records one failed data_profiles call and returns its typed
// error.
func (s *ServiceSession) failDataProfiles(method string, err error) error {
	permission := domainplugin.PermissionDataProfilesOwn
	converted := dataProfileServiceError(ServiceDataProfiles, method, permission, err)
	s.record(ServiceDataProfiles, method, permission, domainplugin.Scope{}, converted.Code)
	return converted
}

// checkDataProfiles verifies the owner permission and confirms the port is
// wired. The permission is unscoped: ownership is enforced per record from the
// profile's provider namespace, never from a caller-supplied scope.
func (s *ServiceSession) checkDataProfiles(method string) (DataProfileService, error) {
	permission := domainplugin.PermissionDataProfilesOwn
	if err := s.check(ServiceDataProfiles, method, permission, domainplugin.Scope{}); err != nil {
		return nil, err
	}
	port := s.dataProfilesPort()
	if port == nil {
		return nil, s.recordFailure(ServiceDataProfiles, method, permission,
			domainplugin.Scope{}, workspaceErrorf(ServiceCodeFault,
				"%v", ErrDataUnavailable))
	}
	return port, nil
}

// DataProfilesList returns every profile whose provider the calling plugin
// declared.
func (s *ServiceSession) DataProfilesList(ctx context.Context) ([]DataProfileView, error) {
	const method = "list"
	port, err := s.checkDataProfiles(method)
	if err != nil {
		return nil, err
	}
	profiles, err := port.ListOwnProfiles(ctx, s.ref.ID)
	if err != nil {
		return nil, s.failDataProfiles(method, err)
	}
	views := make([]DataProfileView, 0, len(profiles))
	for _, profile := range profiles {
		views = append(views, newDataProfileView(profile))
	}
	s.recordSuccess(ServiceDataProfiles, method,
		domainplugin.PermissionDataProfilesOwn, domainplugin.Scope{})
	return views, nil
}

// DataProfilesGet returns one profile owned by the calling plugin. A profile
// owned by another plugin is reported as not found.
func (s *ServiceSession) DataProfilesGet(ctx context.Context,
	id string) (DataProfileView, error) {

	const method = "get"
	port, err := s.checkDataProfiles(method)
	if err != nil {
		return DataProfileView{}, err
	}
	if id == "" {
		return DataProfileView{}, s.failDataProfiles(method,
			workspaceInvalid("data_profiles.get requires a profile ID"))
	}
	profile, err := port.GetOwnProfile(ctx, s.ref.ID, id)
	if err != nil {
		return DataProfileView{}, s.failDataProfiles(method, err)
	}
	s.recordSuccess(ServiceDataProfiles, method,
		domainplugin.PermissionDataProfilesOwn, domainplugin.Scope{})
	return newDataProfileView(profile), nil
}

// DataProfilesCreate validates a draft against the calling plugin's live
// provider declaration, writes secret values to the Vault, and returns the
// stored record with opaque references only.
func (s *ServiceSession) DataProfilesCreate(ctx context.Context,
	draft domainplugin.DataProfileDraft) (DataProfileView, error) {

	const method = "create"
	port, err := s.checkDataProfiles(method)
	if err != nil {
		return DataProfileView{}, err
	}
	defer clear(draft.Secrets)
	profile, err := port.CreateOwnProfile(ctx, s.ref.ID, draft)
	if err != nil {
		return DataProfileView{}, s.failDataProfiles(method, err)
	}
	s.recordSuccess(ServiceDataProfiles, method,
		domainplugin.PermissionDataProfilesOwn, domainplugin.Scope{})
	return newDataProfileView(profile), nil
}

// DataProfilesUpdate replaces the editable part of one owned profile. The
// provider cannot change, and stored secret references are preserved unless
// the draft replaces or clears them.
func (s *ServiceSession) DataProfilesUpdate(ctx context.Context, id string,
	draft domainplugin.DataProfileDraft) (DataProfileView, error) {

	const method = "update"
	port, err := s.checkDataProfiles(method)
	if err != nil {
		return DataProfileView{}, err
	}
	defer clear(draft.Secrets)
	if id == "" {
		return DataProfileView{}, s.failDataProfiles(method,
			workspaceInvalid("data_profiles.update requires a profile ID"))
	}
	profile, err := port.UpdateOwnProfile(ctx, s.ref.ID, id, draft)
	if err != nil {
		return DataProfileView{}, s.failDataProfiles(method, err)
	}
	s.recordSuccess(ServiceDataProfiles, method,
		domainplugin.PermissionDataProfilesOwn, domainplugin.Scope{})
	return newDataProfileView(profile), nil
}

// DataProfilesDelete removes one owned profile and its secret references,
// revokes every live lease for it across the plugin's fibers, and emits the
// generic data_profiles.deleted event to the owning plugin.
func (s *ServiceSession) DataProfilesDelete(ctx context.Context, id string) error {
	const method = "delete"
	port, err := s.checkDataProfiles(method)
	if err != nil {
		return err
	}
	if id == "" {
		return s.failDataProfiles(method,
			workspaceInvalid("data_profiles.delete requires a profile ID"))
	}
	profile, err := port.DeleteOwnProfile(ctx, s.ref.ID, id)
	if err != nil {
		return s.failDataProfiles(method, err)
	}
	s.host.revokeProfileLeases(s.ref.ID, profile.ID)
	s.host.PublishTo(s.ref, domainplugin.EventDataProfileDeleted,
		domainplugin.DataProfileDeletedEvent{ProfileID: profile.ID})
	s.recordSuccess(ServiceDataProfiles, method,
		domainplugin.PermissionDataProfilesOwn, domainplugin.Scope{})
	return nil
}

// DataProfilesResolve returns the declared non-secret fields plus one
// short-lived lease per declared secret field. It never returns a secret
// value, and it keeps no copy beyond the leases themselves.
func (s *ServiceSession) DataProfilesResolve(ctx context.Context,
	id string) (DataProfileResolutionView, error) {

	const method = "resolve"
	permission := domainplugin.PermissionDataProfilesOwn
	port, err := s.checkDataProfiles(method)
	if err != nil {
		return DataProfileResolutionView{}, err
	}
	if id == "" {
		return DataProfileResolutionView{}, s.failDataProfiles(method,
			workspaceInvalid("data_profiles.resolve requires a profile ID"))
	}
	resolution, err := port.ResolveOwnProfile(ctx, s.ref.ID, id)
	if err != nil {
		return DataProfileResolutionView{}, s.failDataProfiles(method, err)
	}
	profileView := newDataProfileView(resolution.Profile)
	profileView.SecretRefs = nil
	view := DataProfileResolutionView{
		Profile: profileView,
		Fields:  resolution.Fields,
		Leases:  make(map[string]DataProfileLeaseView, len(resolution.SecretRefs)),
	}
	if len(resolution.SecretRefs) == 0 {
		s.recordSuccess(ServiceDataProfiles, method, permission, domainplugin.Scope{})
		return view, nil
	}

	fields := make([]string, 0, len(resolution.SecretRefs))
	for field := range resolution.SecretRefs {
		fields = append(fields, field)
	}
	sort.Strings(fields)

	// Reserve every slot before the slow Vault reads, so a resolve either
	// issues the whole set or nothing. The epoch captured here makes a
	// revocation during a read abort the issue instead of publishing a lease
	// under a revoked grant.
	s.reapExpiredLeases()
	epoch, err := s.reserveLeaseSlots(len(fields))
	if err != nil {
		return DataProfileResolutionView{}, s.failDataProfiles(method, err)
	}
	pending := len(fields)
	issued := make(map[Handle]*secretLease, len(fields))
	cleanup := func() {
		s.releaseLeaseSlots(pending)
		for handle, lease := range issued {
			s.dropLease(handle, lease)
		}
	}
	ttl := s.host.limits.SecretLeaseTTL
	for _, field := range fields {
		value, secretErr := port.ProfileSecretValue(ctx, s.ref.ID, id, field)
		if secretErr != nil {
			cleanup()
			return DataProfileResolutionView{}, s.failDataProfiles(method, secretErr)
		}
		if len(value) > s.host.limits.SecretValueBytes {
			cleanup()
			return DataProfileResolutionView{}, s.failDataProfiles(method,
				workspaceLimit("a profile secret exceeds the %d-byte lease limit",
					s.host.limits.SecretValueBytes))
		}
		now := s.host.now()
		lease := &secretLease{
			permission: permission,
			profile:    id,
			value:      []byte(value),
			expires:    now.Add(ttl),
		}
		handle, commitErr := s.commitLease(epoch, lease, nil)
		if commitErr != nil {
			lease.clear()
			// commitLease already released the one pending slot it consumed.
			if pending > 0 {
				pending--
			}
			cleanup()
			return DataProfileResolutionView{}, s.failDataProfiles(method, commitErr)
		}
		pending--
		lease.handle = handle
		issued[handle] = lease
		view.Leases[field] = DataProfileLeaseView{Handle: handle, ExpiresAt: lease.expires}
		// The lease issue is audited separately from the resolution so a host
		// operator can see exactly how many secret handles were minted.
		s.record(ServiceVault, "lease_issue", permission, domainplugin.Scope{}, ServiceCodeOK)
	}
	s.recordSuccess(ServiceDataProfiles, method, permission, domainplugin.Scope{})
	return view, nil
}

// revokeProfileLeases destroys every live lease this session issued for one
// profile. Deleting a profile must not leave a readable handle behind.
func (s *ServiceSession) revokeProfileLeases(profileID string) {
	if s == nil || profileID == "" {
		return
	}
	s.mu.Lock()
	var handles []Handle
	var leases []*secretLease
	for handle, lease := range s.leases {
		if lease.profile != profileID {
			continue
		}
		handles = append(handles, handle)
		leases = append(leases, lease)
		delete(s.leases, handle)
	}
	table := s.handles
	s.mu.Unlock()
	for i, lease := range leases {
		lease.clear()
		if table != nil {
			_ = table.Release(handles[i])
		}
	}
}
