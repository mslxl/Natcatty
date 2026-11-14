package plugin_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpluginabi "github.com/mslxl/natcatty/domain/plugin/abi"
)

type settingsPluginResponse struct {
	Settings   map[string]any `json:"settings"`
	Generation uint64         `json:"generation"`
}

func dispatchSettingsPlugin(t *testing.T, session *appplugin.ServiceSession) settingsPluginResponse {
	t.Helper()
	got := dispatchService(t, session, "settings",
		domainpluginabi.SettingsMethodPlugin, "{}")
	if got.Code != appplugin.ServiceCodeOK {
		t.Fatalf("settings.plugin = %+v", got)
	}
	var response settingsPluginResponse
	if err := json.Unmarshal(got.Data, &response); err != nil {
		t.Fatalf("settings.plugin data = %s: %v", got.Data, err)
	}
	return response
}

func TestSettingsPluginReadsOnlyTheCallersOwnConfiguration(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	// No permission is granted: a plugin can always read its own settings.
	response := dispatchSettingsPlugin(t, fixture.session)
	if response.Settings["greeting"] != "hello" || len(response.Settings) != 1 {
		t.Fatalf("caller settings = %+v", response.Settings)
	}
	if response.Generation != 0 {
		t.Fatalf("initial generation = %d, want 0", response.Generation)
	}

	// The result is a copy: a guest mutating it cannot change the host's
	// effective configuration.
	response.Settings["greeting"] = "mutated"
	if got := fixture.session.Config()["greeting"]; got != "hello" {
		t.Fatalf("guest mutation changed the effective config: %v", got)
	}

	// Another plugin sees only its own values; there is no parameter that names
	// a different plugin.
	otherRef := appplugin.PluginRef{
		ID: "acme.other", Name: "Other", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile,
	}
	other := fixture.host.Open(otherRef,
		domainplugin.NewFiberID("installed", otherRef.ID, 2),
		map[string]any{"greeting": "other", "private": "other-only"})
	if other == nil {
		t.Fatal("opening the second plugin session failed")
	}
	other.BindHandles(appplugin.NewHandleTable(appplugin.MaxHandles))
	otherResponse := dispatchSettingsPlugin(t, other)
	if otherResponse.Settings["greeting"] != "other" ||
		otherResponse.Settings["private"] != "other-only" ||
		len(otherResponse.Settings) != 2 {
		t.Fatalf("second plugin settings = %+v", otherResponse.Settings)
	}

	// Settings writes are host-owned. The service exposes no write method, so a
	// guest cannot change even its own configuration through it.
	write := dispatchService(t, fixture.session, "settings", 99,
		`{"greeting":"pwned"}`)
	if write.Code != appplugin.ServiceCodeInvalid {
		t.Fatalf("settings write code = %q, want invalid", write.Code)
	}
	if got := fixture.session.Config()["greeting"]; got != "hello" {
		t.Fatalf("settings write changed the effective config: %v", got)
	}
}

// TestSettingsGenerationPersistsAcrossHostRestart proves the generation no
// longer resets to zero when a new HostServices opens over the same settings
// state, and that a schema/configuration change cannot lower it. The generation
// is bookkeeping, not a settings field: it survives a fresh host with no
// session and no manifest.
func TestSettingsGenerationPersistsAcrossHostRestart(t *testing.T) {
	store := appplugin.NewMemoryConfigStore()
	ref := appplugin.PluginRef{ID: "acme.settings", Name: "Acme Settings",
		Version: "1.0.0", Source: domainplugin.SourceLocalFile}

	first := appplugin.NewHostServices(appplugin.ServiceDeps{Generations: store})
	if got, err := first.SettingsChanged(ref); err != nil || got != 1 {
		t.Fatalf("first generation = %d, %v; want 1", got, err)
	}
	first.CloseAll()

	restarted := appplugin.NewHostServices(appplugin.ServiceDeps{Generations: store})
	if got, err := restarted.SettingsGeneration(ref.ID); err != nil || got < 1 {
		t.Fatalf("generation after restart = %d, %v; want at least 1", got, err)
	}
	if got, err := restarted.SettingsChanged(ref); err != nil || got <= 1 {
		t.Fatalf("generation after restart save = %d, %v; want strictly above 1", got, err)
	}
	restarted.CloseAll()

	// A further restart continues above the newest change; a schema change is
	// represented by reopening without any settings schema and must not lower
	// the persisted counter.
	again := appplugin.NewHostServices(appplugin.ServiceDeps{Generations: store})
	if got, err := again.SettingsGeneration(ref.ID); err != nil || got < 2 {
		t.Fatalf("generation after second restart = %d, %v; want at least 2", got, err)
	}
	if got, err := again.SettingsChanged(ref); err != nil || got <= 2 {
		t.Fatalf("generation after second restart save = %d, %v; want above 2", got, err)
	}
	again.CloseAll()

	stored, err := store.LoadGeneration(context.Background(), ref.ID)
	if err != nil {
		t.Fatalf("LoadGeneration: %v", err)
	}
	if stored < 3 {
		t.Fatalf("persisted generation = %d, want at least 3", stored)
	}
	// The store itself never lowers a generation even if a stale save races in.
	if err := store.SaveGeneration(context.Background(), ref.ID, 1); err != nil {
		t.Fatalf("stale SaveGeneration: %v", err)
	}
	if lowered, _ := store.LoadGeneration(context.Background(), ref.ID); lowered != stored {
		t.Fatalf("stale save lowered generation: %d -> %d", stored, lowered)
	}
}

// TestSettingsGenerationConcurrentReadAndSave exercises the same counters from
// many goroutines under -race and proves each save gets a unique, increasing
// generation and the persisted floor is the last returned value.
func TestSettingsGenerationConcurrentReadAndSave(t *testing.T) {
	store := appplugin.NewMemoryConfigStore()
	ref := appplugin.PluginRef{ID: "acme.settings", Name: "Acme Settings"}
	host := appplugin.NewHostServices(appplugin.ServiceDeps{Generations: store})
	defer host.CloseAll()

	const writers = 8
	const saves = 25
	generations := make(chan uint64, writers*saves)
	var wait sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for i := 0; i < saves; i++ {
				generation, err := host.SettingsChanged(ref)
				if err != nil {
					t.Errorf("SettingsChanged: %v", err)
					return
				}
				generations <- generation
			}
		}()
	}
	for reader := 0; reader < 4; reader++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for i := 0; i < saves; i++ {
				_, _ = host.SettingsGeneration(ref.ID)
			}
		}()
	}
	wait.Wait()
	close(generations)

	seen := make(map[uint64]bool, writers*saves)
	var highest uint64
	for generation := range generations {
		if generation == 0 || seen[generation] {
			t.Fatalf("generation %d was duplicated or zero", generation)
		}
		seen[generation] = true
		if generation > highest {
			highest = generation
		}
	}
	if len(seen) != writers*saves {
		t.Fatalf("generations = %d, want %d", len(seen), writers*saves)
	}
	stored, err := store.LoadGeneration(context.Background(), ref.ID)
	if err != nil {
		t.Fatalf("LoadGeneration: %v", err)
	}
	if stored != highest {
		t.Fatalf("persisted generation = %d, want highest returned %d", stored, highest)
	}
}

func TestSettingsChangedTargetsTheOwnerAndAdvancesGeneration(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	eventScope := domainplugin.Scope{
		Kind: domainplugin.ScopeEvents, Event: string(domainplugin.EventSettingsChanged),
	}
	fixture.grant(domainplugin.PermissionEventsSubscribe, eventScope)
	ownerSub, err := fixture.session.EventsSubscribe(string(domainplugin.EventSettingsChanged))
	if err != nil {
		t.Fatalf("owner EventsSubscribe: %v", err)
	}

	otherRef := appplugin.PluginRef{
		ID: "acme.other", Name: "Other", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile,
	}
	other := fixture.host.Open(otherRef,
		domainplugin.NewFiberID("installed", otherRef.ID, 2), nil)
	if other == nil {
		t.Fatal("opening the second plugin session failed")
	}
	other.BindHandles(appplugin.NewHandleTable(appplugin.MaxHandles))
	fixture.authority.Grant(appplugin.SubjectForRef(otherRef), domainplugin.PermissionGrant{
		Permission:  domainplugin.PermissionEventsSubscribe,
		Scope:       eventScope,
		Persistence: domainplugin.GrantPersistenceSession,
		Origin:      domainplugin.GrantOriginConsent,
		GrantedAt:   *fixture.now,
	})
	otherSub, err := other.EventsSubscribe(string(domainplugin.EventSettingsChanged))
	if err != nil {
		t.Fatalf("other EventsSubscribe: %v", err)
	}

	if generation, err := fixture.host.SettingsChanged(fixture.ref); err != nil || generation != 1 {
		t.Fatalf("first generation = %d, %v; want 1", generation, err)
	}
	events, err := fixture.session.EventsPoll(ownerSub, 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("owner events = %+v, %v", events, err)
	}
	if events[0].Type != domainplugin.EventSettingsChanged {
		t.Fatalf("owner event type = %q", events[0].Type)
	}
	if string(events[0].Data) != `{"generation":1}` {
		t.Fatalf("owner event data = %s", events[0].Data)
	}
	if otherEvents, err := other.EventsPoll(otherSub, 0); err != nil || len(otherEvents) != 0 {
		t.Fatalf("other plugin received settings.changed: %+v, %v", otherEvents, err)
	}

	response := dispatchSettingsPlugin(t, fixture.session)
	if response.Generation != 1 {
		t.Fatalf("settings.plugin generation = %d, want 1", response.Generation)
	}
	if generation, err := fixture.host.SettingsChanged(fixture.ref); err != nil || generation != 2 {
		t.Fatalf("second generation = %d, %v; want 2", generation, err)
	}
	response = dispatchSettingsPlugin(t, fixture.session)
	if response.Generation != 2 {
		t.Fatalf("settings.plugin second generation = %d, want 2", response.Generation)
	}
	if got, err := fixture.host.SettingsGeneration(otherRef.ID); err != nil || got != 0 {
		t.Fatalf("other plugin generation = %d, %v; want 0", got, err)
	}
}

type failingGenerationStore struct {
	err error
}

func (s failingGenerationStore) LoadGeneration(context.Context, string) (uint64, error) {
	return 0, nil
}

func (s failingGenerationStore) SaveGeneration(context.Context, string, uint64) error {
	return s.err
}

// TestSettingsGenerationSaveErrorIsTypedAndPublishesNothing proves a failed
// generation save never advances the in-memory counter and never emits a
// settings.changed event that claims a change the store did not commit.
func TestSettingsGenerationSaveErrorIsTypedAndPublishesNothing(t *testing.T) {
	saveErr := errors.New("generation disk is read-only")
	store := failingGenerationStore{err: saveErr}
	fixture := newServiceFixture(t, defaultServiceLimits(),
		func(deps *appplugin.ServiceDeps) { deps.Generations = store })
	eventScope := domainplugin.Scope{
		Kind: domainplugin.ScopeEvents, Event: string(domainplugin.EventSettingsChanged),
	}
	fixture.grant(domainplugin.PermissionEventsSubscribe, eventScope)
	sub, err := fixture.session.EventsSubscribe(string(domainplugin.EventSettingsChanged))
	if err != nil {
		t.Fatalf("EventsSubscribe: %v", err)
	}

	generation, err := fixture.host.SettingsChanged(fixture.ref)
	if err == nil || !errors.Is(err, appplugin.ErrSettingsGeneration) ||
		!errors.Is(err, saveErr) {
		t.Fatalf("SettingsChanged error = %v, want typed generation error", err)
	}
	if generation != 0 {
		t.Fatalf("failed save advanced generation to %d, want 0", generation)
	}
	events, err := fixture.session.EventsPoll(sub, 0)
	if err != nil || len(events) != 0 {
		t.Fatalf("failed save published %+v, %v", events, err)
	}
	if value, err := fixture.host.SettingsGeneration(fixture.ref.ID); err != nil || value != 0 {
		t.Fatalf("generation after failed save = %d, %v; want 0", value, err)
	}
}

var errCorruptGeneration = errors.New("generation file is corrupt")

// generationFloorError is the store-side contract the host consumes: the
// error carries the last known monotonic floor so a fresh host never reports a
// generation below it.
type generationFloorError struct {
	floor uint64
}

func (e generationFloorError) Error() string { return errCorruptGeneration.Error() }

func (e generationFloorError) Unwrap() error { return errCorruptGeneration }

func (e generationFloorError) GenerationFloor() uint64 { return e.floor }

// corruptGenerationStore models a persisted generation that failed closed: it
// reports the last known floor, refuses every save, and only becomes writable
// again after an explicit repair.
type corruptGenerationStore struct {
	mu      sync.Mutex
	stored  uint64
	corrupt bool
	saves   int
}

func (s *corruptGenerationStore) LoadGeneration(context.Context, string) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.corrupt {
		return s.stored, generationFloorError{floor: s.stored}
	}
	return s.stored, nil
}

func (s *corruptGenerationStore) SaveGeneration(_ context.Context, _ string, generation uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.corrupt {
		return generationFloorError{floor: s.stored}
	}
	if generation > s.stored {
		s.stored = generation
	}
	s.saves++
	return nil
}

func (s *corruptGenerationStore) snapshot() (stored uint64, corrupt bool, saves int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stored, s.corrupt, s.saves
}

func (s *corruptGenerationStore) repair() {
	s.mu.Lock()
	s.corrupt = false
	s.mu.Unlock()
}

// TestSettingsGenerationCorruptionFailsClosedWithoutLowering proves corruption
// is never treated as zero: the last observed floor survives, the host refuses
// to overwrite it, no change event claims a failed save, a fresh host stays at
// or above the floor, and an explicit repair resumes above it.
func TestSettingsGenerationCorruptionFailsClosedWithoutLowering(t *testing.T) {
	store := &corruptGenerationStore{stored: 41, corrupt: true}
	const pluginID = "acme.services"

	fixture := newServiceFixture(t, defaultServiceLimits(),
		func(deps *appplugin.ServiceDeps) { deps.Generations = store })
	eventScope := domainplugin.Scope{
		Kind: domainplugin.ScopeEvents, Event: string(domainplugin.EventSettingsChanged),
	}
	fixture.grant(domainplugin.PermissionEventsSubscribe, eventScope)
	sub, err := fixture.session.EventsSubscribe(string(domainplugin.EventSettingsChanged))
	if err != nil {
		t.Fatalf("EventsSubscribe: %v", err)
	}

	generation, err := fixture.host.SettingsChanged(fixture.ref)
	if err == nil || !errors.Is(err, appplugin.ErrSettingsGeneration) ||
		!errors.Is(err, errCorruptGeneration) {
		t.Fatalf("SettingsChanged corrupt generation error = %v", err)
	}
	if generation < 41 {
		t.Fatalf("generation = %d after corruption, want at least the 41 floor", generation)
	}
	events, err := fixture.session.EventsPoll(sub, 0)
	if err != nil || len(events) != 0 {
		t.Fatalf("corrupt generation published %+v, %v", events, err)
	}
	if stored, corrupt, saves := store.snapshot(); stored != 41 || !corrupt || saves != 0 {
		t.Fatalf("corrupt store changed: stored=%d corrupt=%v saves=%d", stored, corrupt, saves)
	}

	// A fresh host over the same store keeps the floor and still refuses to
	// persist a lower value.
	restarted := appplugin.NewHostServices(appplugin.ServiceDeps{Generations: store})
	if value, err := restarted.SettingsGeneration(pluginID); err == nil || value < 41 {
		t.Fatalf("fresh host generation = %d, %v; want at least 41 and an error", value, err)
	}
	if value, err := restarted.SettingsChanged(fixture.ref); err == nil || value < 41 {
		t.Fatalf("fresh host save = %d, %v; want refusal at the floor", value, err)
	}
	if stored, corrupt, saves := store.snapshot(); stored != 41 || !corrupt || saves != 0 {
		t.Fatalf("fresh host changed the corrupt store: stored=%d corrupt=%v saves=%d",
			stored, corrupt, saves)
	}

	// An explicit repair makes the floor durable again; the next save advances
	// strictly above it and publishes exactly one event.
	store.repair()
	generation, err = fixture.host.SettingsChanged(fixture.ref)
	if err != nil || generation != 42 {
		t.Fatalf("generation after repair = %d, %v; want 42", generation, err)
	}
	events, err = fixture.session.EventsPoll(sub, 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("post-repair events = %+v, %v", events, err)
	}
	if stored, corrupt, saves := store.snapshot(); stored != 42 || corrupt || saves != 1 {
		t.Fatalf("repaired store = stored %d corrupt %v saves %d; want 42, false, 1",
			stored, corrupt, saves)
	}
}
