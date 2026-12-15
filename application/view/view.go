// Package view owns the View Contribution registry and the live View
// Instances. A ViewContribution is a plugin-declared view; a ViewInstance is
// one live presentation for a fixed context. The registry is keyed by
// (viewId, contextKey), and multi-instance is opt-in.
//
// The shell owns the surfaces that render an instance; this package owns only
// identity, placement policy, and the bounded restore state. Every declared
// placement is served: Pane, Tab, Page, Window, and Aside.
package view

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
)

// Owner identifies the plugin behind a View Contribution.
type Owner struct {
	PluginID    string
	PluginName  string
	Version     string
	Development bool
	Source      domainplugin.Source
}

// Contribution is one registered view declaration with its qualified id.
type Contribution struct {
	ID      string
	LocalID string
	Title   string
	// TitleKey names a catalog message resolved at display time in the host
	// locale. Title stays the literal fallback.
	TitleKey   string
	Placements []domainplugin.Placement
	Instances  domainplugin.InstancePolicy
	// Context is global or Host-scoped. Empty means global.
	Context domainplugin.ViewContextKind
	// Home is the optional Home navigation metadata of a Page view.
	Home domainplugin.ViewHome
	// Side is the preferred split side for Pane and Tab placements.
	Side domainplugin.ViewSide
	// MinWidth and MinHeight are the preferred minimum size in logical pixels.
	MinWidth  int
	MinHeight int
	// Surface is native or the sandboxed webview. Empty means native.
	Surface domainplugin.ViewSurface
	// Entry is the packaged HTML entry of a webview View.
	Entry string
	// Bridge is the fixed backend method allowlist page code may call.
	Bridge []string
	// SectionBacked means a Vault section supplies the only navigation entry.
	SectionBacked bool
	Owner         Owner
}

// Allows reports whether the contribution declares placement p.
func (c Contribution) Allows(p domainplugin.Placement) bool {
	for _, placement := range c.Placements {
		if placement == p {
			return true
		}
	}
	return false
}

// Disposer removes one registered contribution and closes its live instances.
// It is idempotent.
type Disposer func()

// Registry errors.
var (
	// ErrUnknownView reports an open or lookup for an unregistered view.
	ErrUnknownView = errors.New("view: unknown view contribution")
	// ErrDuplicateView reports a second registration of the same qualified id.
	ErrDuplicateView = errors.New("view: duplicate view contribution")
	// ErrPlacementDenied reports a placement the contribution did not declare.
	ErrPlacementDenied = errors.New("view: placement is not allowed by the contribution")
	// ErrPlacementNotServed is kept for callers compiled against the earlier
	// Pane-only host. Every declared placement is served now.
	ErrPlacementNotServed = errors.New("view: placement is not served by this host")
	// ErrUnknownInstance reports a move, duplicate, or lookup for an instance
	// id that is not live.
	ErrUnknownInstance = errors.New("view: unknown view instance")
	// ErrPageRequiresSingleton is kept for callers compiled against the
	// singleton-Page host. Multi-instance Pages are opened now; each instance
	// owns its own Page slot.
	ErrPageRequiresSingleton = errors.New("view: the page placement requires a singleton view")
	// ErrPageOccupied is kept for callers compiled against the one-Page-per-view
	// host. Page slots are keyed by instance id now.
	ErrPageOccupied = errors.New("view: the view page is occupied by another instance")
	// ErrDuplicateSingleton reports a duplicate of a singleton contribution.
	ErrDuplicateSingleton = errors.New("view: only multi-instance views can be duplicated")
	// ErrInstanceClosed reports a mutation on a closed instance.
	ErrInstanceClosed = errors.New("view: the instance is closed")
	// ErrStateTooLarge reports restore state above MaxViewStateBytes.
	ErrStateTooLarge = errors.New("view: restore state exceeds the 64 KiB limit")
	// ErrContextInvalid reports a context key the contribution cannot accept.
	// A global view accepts only "global"; a Host view needs the Host id the
	// host derived, never an arbitrary guest key.
	ErrContextInvalid = errors.New("view: context is not allowed by the contribution")
	// ErrOpenModeInvalid reports an unknown open mode.
	ErrOpenModeInvalid = errors.New("view: unknown open mode")
	// ErrInstanceCollision reports a requested stable instance id already used
	// by a different live instance.
	ErrInstanceCollision = errors.New("view: instance id is already in use")
	// ErrClosed reports a registration or open on a closed registry.
	ErrClosed = errors.New("view: registry is closed")
)

// Registry is the host-side registry of View Contributions and live
// instances. It is safe for concurrent use.
type Registry struct {
	mu            sync.Mutex
	contributions map[string]*registered
	instances     map[string]*Instance
	singletons    map[string]*Instance
	// pages holds every instance occupying a Page slot, keyed by the stable
	// instance id. A multi-instance Page contribution may have several open
	// pages at once; each one restores by its own id.
	pages map[string]*Instance
	// issued records every instance id this registry ever handed out, including
	// restored and explicit ids and ids whose instance has since closed. A
	// generated id never repeats one, so a new instance can never alias the
	// session or restore descriptor of an older one.
	issued   map[string]bool
	next     uint64
	closed   bool
	localize func(Owner, string, string) string
}

type registered struct {
	contribution Contribution
	instances    map[*Instance]bool
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		contributions: make(map[string]*registered),
		instances:     make(map[string]*Instance),
		singletons:    make(map[string]*Instance),
		pages:         make(map[string]*Instance),
		issued:        make(map[string]bool),
	}
}

// nextInstanceID allocates a generated instance id that has never been issued
// in this session. The caller holds r.mu.
func (r *Registry) nextInstanceID() string {
	for {
		r.next++
		id := fmt.Sprintf("vi-%d", r.next)
		if r.issued[id] {
			continue
		}
		r.issued[id] = true
		return id
	}
}

// reserveInstanceID records an explicit or restored id. A numeric vi-N id
// advances the generator past it, so a later generated id is both unused and
// monotonically above every id already restored. The caller holds r.mu.
func (r *Registry) reserveInstanceID(id string) {
	r.issued[id] = true
	number, ok := strings.CutPrefix(id, "vi-")
	if !ok {
		return
	}
	value, err := strconv.ParseUint(number, 10, 64)
	if err != nil {
		return
	}
	if value > r.next {
		r.next = value
	}
}

// SetLocalizer installs the host contribution localizer. A contribution's
// TitleKey is resolved on every Title call, so a locale change updates open
// views without reopening them.
func (r *Registry) SetLocalizer(fn func(Owner, string, string) string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.localize = fn
	r.mu.Unlock()
}

func (r *Registry) localizeTitle(owner Owner, key, literal string) string {
	if r == nil || key == "" {
		return literal
	}
	r.mu.Lock()
	fn := r.localize
	r.mu.Unlock()
	if fn == nil {
		return literal
	}
	return fn(owner, key, literal)
}

// Register publishes one View Contribution for an owner. The qualified id keeps
// plugins disjoint. The returned disposer removes the view and closes every
// instance it owns.
func (r *Registry) Register(owner Owner, declaration domainplugin.ViewContribution) (Disposer, error) {
	if r == nil {
		return nil, ErrClosed
	}
	if owner.PluginID == "" || declaration.ID == "" {
		return nil, fmt.Errorf("view: owner and view id are required")
	}
	if len(declaration.Placements) == 0 {
		return nil, fmt.Errorf("view: %s declares no placements", declaration.ID)
	}
	for _, placement := range declaration.Placements {
		if !placement.Valid() {
			return nil, fmt.Errorf("view: %s declares unknown placement %q", declaration.ID, placement)
		}
	}
	if !declaration.Instances.Valid() {
		return nil, fmt.Errorf("view: %s declares unknown instance policy %q", declaration.ID, declaration.Instances)
	}
	if declaration.Instances == "" {
		declaration.Instances = domainplugin.InstanceSingleton
	}
	if !declaration.Context.Valid() {
		return nil, fmt.Errorf("view: %s declares unknown context %q", declaration.ID, declaration.Context)
	}
	if !declaration.Side.Valid() {
		return nil, fmt.Errorf("view: %s declares unknown side %q", declaration.ID, declaration.Side)
	}
	if declaration.MinWidth < 0 || declaration.MinWidth > domainplugin.MaxViewMinSize ||
		declaration.MinHeight < 0 || declaration.MinHeight > domainplugin.MaxViewMinSize {
		return nil, fmt.Errorf("view: %s declares an out-of-range minimum size", declaration.ID)
	}
	if declaration.Context.Effective() != domainplugin.ViewContextGlobal && declaration.Allows(domainplugin.PlacementPage) {
		return nil, fmt.Errorf("view: %s may not declare the page placement with the %q context",
			declaration.ID, declaration.Context)
	}
	qualified := domainplugin.QualifiedViewID(owner.PluginID, declaration.ID)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, ErrClosed
	}
	if _, exists := r.contributions[qualified]; exists {
		r.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrDuplicateView, qualified)
	}
	registeredView := &registered{
		contribution: Contribution{
			ID:            qualified,
			LocalID:       declaration.ID,
			Title:         declaration.Title,
			TitleKey:      declaration.TitleKey,
			Placements:    append([]domainplugin.Placement(nil), declaration.Placements...),
			Instances:     declaration.Instances,
			Context:       declaration.Context,
			Home:          declaration.Home,
			Side:          declaration.Side,
			MinWidth:      declaration.MinWidth,
			MinHeight:     declaration.MinHeight,
			Surface:       declaration.Surface,
			Entry:         declaration.Entry,
			Bridge:        append([]string(nil), declaration.Bridge...),
			SectionBacked: declaration.SectionBacked,
			Owner:         owner,
		},
		instances: make(map[*Instance]bool),
	}
	r.contributions[qualified] = registeredView
	r.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() { r.unregister(qualified) })
	}, nil
}

func (r *Registry) unregister(qualified string) {
	r.mu.Lock()
	registeredView := r.contributions[qualified]
	delete(r.contributions, qualified)
	var instances []*Instance
	if registeredView != nil {
		for instance := range registeredView.instances {
			instances = append(instances, instance)
		}
	}
	for _, instance := range instances {
		delete(r.instances, instance.id)
		delete(r.singletons, singletonKey(instance.viewID, instance.contextKey))
		delete(r.pages, instance.id)
	}
	r.mu.Unlock()
	for _, instance := range instances {
		instance.close()
	}
}

// Contribution returns one registered contribution by qualified id.
func (r *Registry) Contribution(qualified string) (Contribution, bool) {
	if r == nil {
		return Contribution{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	registeredView, ok := r.contributions[qualified]
	if !ok {
		return Contribution{}, false
	}
	return copyContribution(registeredView.contribution), true
}

// ResolveTitle returns a registered contribution's display title resolved in
// the current host locale, with the manifest literal as the fallback.
func (r *Registry) ResolveTitle(qualified string) (string, bool) {
	if r == nil {
		return "", false
	}
	r.mu.Lock()
	registeredView := r.contributions[qualified]
	if registeredView == nil {
		r.mu.Unlock()
		return "", false
	}
	contribution := registeredView.contribution
	r.mu.Unlock()
	return r.localizeTitle(contribution.Owner, contribution.TitleKey, contribution.Title), true
}

// ResolveHomeTitle returns a contribution's Home navigation title: its Home
// label key when present, else the ordinary localized title. The manifest
// literal remains the fallback.
func (r *Registry) ResolveHomeTitle(qualified string) (string, bool) {
	if r == nil {
		return "", false
	}
	r.mu.Lock()
	registeredView := r.contributions[qualified]
	if registeredView == nil {
		r.mu.Unlock()
		return "", false
	}
	contribution := registeredView.contribution
	r.mu.Unlock()
	title := r.localizeTitle(contribution.Owner, contribution.TitleKey, contribution.Title)
	if contribution.Home.LabelKey != "" {
		title = r.localizeTitle(contribution.Owner, contribution.Home.LabelKey, title)
	}
	return title, true
}

// Contributions returns every registered contribution ordered by qualified id.
func (r *Registry) Contributions() []Contribution {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Contribution, 0, len(r.contributions))
	for _, registeredView := range r.contributions {
		out = append(out, copyContribution(registeredView.contribution))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// OpenMode selects what opening an already-live instance of a multi-instance
// view does. Empty and OpenNewInstance both open a new instance.
type OpenMode string

const (
	// OpenFocusExisting focuses the matching live instance instead of opening
	// another one. A singleton contribution always behaves this way.
	OpenFocusExisting OpenMode = "focus-existing"
	// OpenNewInstance always opens a new multi-instance instance.
	OpenNewInstance OpenMode = "new-instance"
)

// Valid reports whether m is a declared open mode. Empty is valid.
func (m OpenMode) Valid() bool {
	return m == "" || m == OpenFocusExisting || m == OpenNewInstance
}

// ViewTarget is the host surface an open request prefers: the active Host Tab
// and the split side inside it. It is meaningful for Pane and Tab placements;
// the host shell resolves an empty TabID to the active Tab. A guest never
// supplies the Host id, and the target can never move a View to another
// plugin's surface.
type ViewTarget struct {
	TabID string
	Side  domainworkspace.Side
}

// Valid reports whether the target shape is acceptable.
func (t ViewTarget) Valid() bool {
	if len(t.TabID) > 128 {
		return false
	}
	for _, r := range t.TabID {
		if r == 0 || r < 0x20 {
			return false
		}
	}
	return t.Side == "" || t.Side.Valid()
}

// OpenRequest asks for one View Instance.
type OpenRequest struct {
	ViewID     string
	ContextKey string
	Placement  domainplugin.Placement
	State      []byte
	// Mode is focus-existing or new-instance. It never changes the
	// contribution's instance policy: a guest cannot downgrade a multi view to
	// a singleton.
	Mode OpenMode
	// Target is the active Host Tab and split side for Pane and Tab
	// placements. Zero values use the host's defaults.
	Target ViewTarget
	// InstanceID is the stable id a restored instance had in a previous run.
	// Empty allocates a fresh id. Reusing a live id returns that instance.
	InstanceID string
}

// Open returns a live View Instance for the request. A singleton contribution
// returns the existing instance for the same (viewId, contextKey) and reports
// created=false. A multi-instance contribution creates one per request; with
// OpenFocusExisting it returns a matching live instance instead. Every Page
// instance owns its own Page slot keyed by instance id.
func (r *Registry) Open(request OpenRequest) (*Instance, bool, error) {
	if r == nil {
		return nil, false, ErrClosed
	}
	if request.Placement == "" {
		request.Placement = domainplugin.PlacementPane
	}
	if !request.Mode.Valid() {
		return nil, false, fmt.Errorf("%w: %s", ErrOpenModeInvalid, request.Mode)
	}
	if !request.Target.Valid() {
		return nil, false, fmt.Errorf("view: invalid open target")
	}
	if len(request.State) > domainworkspace.MaxViewStateBytes {
		return nil, false, ErrStateTooLarge
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, false, ErrClosed
	}
	registeredView, ok := r.contributions[request.ViewID]
	if !ok {
		return nil, false, fmt.Errorf("%w: %s", ErrUnknownView, request.ViewID)
	}
	if !request.Placement.Valid() || !registeredView.contribution.Allows(request.Placement) {
		return nil, false, fmt.Errorf("%w: %s for %s", ErrPlacementDenied, request.Placement, request.ViewID)
	}
	contextKey, err := normalizeContext(registeredView.contribution, request.ContextKey)
	if err != nil {
		return nil, false, err
	}
	request.ContextKey = contextKey
	multi := registeredView.contribution.Instances.Multi()
	if request.InstanceID != "" {
		if !validInstanceID(request.InstanceID) {
			return nil, false, fmt.Errorf("view: invalid instance id %q", request.InstanceID)
		}
		if existing := r.instances[request.InstanceID]; existing != nil && !existing.isClosed() {
			if existing.viewID != request.ViewID {
				return nil, false, fmt.Errorf("%w: %s", ErrInstanceCollision, request.InstanceID)
			}
			r.reserveInstanceID(request.InstanceID)
			if request.Placement == domainplugin.PlacementPage {
				r.pages[existing.id] = existing
			}
			return existing, false, nil
		}
	}
	if multi && request.Mode == OpenFocusExisting {
		if existing := r.focusCandidate(request.ViewID, request.ContextKey, request.Placement); existing != nil {
			return existing, false, nil
		}
	}
	key := singletonKey(request.ViewID, request.ContextKey)
	if !multi {
		if existing := r.singletons[key]; existing != nil && !existing.isClosed() {
			if request.Placement == domainplugin.PlacementPage &&
				existing.Placement() != domainplugin.PlacementPage {
				existing.setPlacement(domainplugin.PlacementPage)
				r.pages[existing.id] = existing
			}
			return existing, false, nil
		}
	}
	id := request.InstanceID
	if id == "" {
		id = r.nextInstanceID()
	} else {
		r.reserveInstanceID(id)
	}
	instance := &Instance{
		registry:     r,
		id:           id,
		viewID:       request.ViewID,
		contextKey:   request.ContextKey,
		contribution: registeredView.contribution,
		placement:    request.Placement,
		state:        append([]byte(nil), request.State...),
	}
	r.instances[instance.id] = instance
	if !multi {
		r.singletons[key] = instance
	}
	if request.Placement == domainplugin.PlacementPage {
		r.pages[instance.id] = instance
	}
	registeredView.instances[instance] = true
	return instance, true, nil
}

// focusCandidate returns a live multi-instance instance for a view and
// context, preferring the requested placement. The lowest id wins so focus is
// deterministic.
func (r *Registry) focusCandidate(viewID, contextKey string, placement domainplugin.Placement) *Instance {
	var candidates []*Instance
	for _, instance := range r.instances {
		if instance.viewID != viewID || instance.contextKey != contextKey || instance.isClosed() {
			continue
		}
		candidates = append(candidates, instance)
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].id < candidates[j].id })
	for _, instance := range candidates {
		if instance.Placement() == placement {
			return instance
		}
	}
	return candidates[0]
}

// normalizeContext validates the context key against the contribution's
// declared kind. A global view accepts only "global"; a Host view accepts the
// Host id the host derived, never a guest-supplied arbitrary key.
func normalizeContext(contribution Contribution, key string) (string, error) {
	key = strings.TrimSpace(key)
	if len(key) > 128 {
		return "", fmt.Errorf("%w: the context is too long", ErrContextInvalid)
	}
	for _, r := range key {
		if r == 0 || unicode.IsControl(r) {
			return "", fmt.Errorf("%w: the context contains control characters", ErrContextInvalid)
		}
	}
	switch contribution.Context.Effective() {
	case domainplugin.ViewContextHost:
		if key == "" || key == "global" {
			return "", fmt.Errorf("%w: a host view needs a host context, got %q", ErrContextInvalid, key)
		}
		return key, nil
	default:
		// An undeclared context stays permissive so a single-View plugin from
		// an older package keeps opening with whatever host context it already
		// persisted. A declared global view accepts only "global"; the host
		// never hands a guest-chosen key to either kind.
		if contribution.Context == "" {
			if key == "" {
				return "global", nil
			}
			return key, nil
		}
		if key == "" || key == "global" {
			return "global", nil
		}
		return "", fmt.Errorf("%w: a global view accepts only the global context, got %q",
			ErrContextInvalid, key)
	}
}

// validInstanceID bounds a restored instance id: short, printable, and free of
// separators that a persistence key cannot carry.
func validInstanceID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for index, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case (r == '.' || r == '_' || r == '-' || r == ':') && index > 0:
		default:
			return false
		}
	}
	return true
}

// Move relocates a live instance to another declared placement. The instance
// identity, context, and state are unchanged. The move is atomic: an
// undeclared placement, a Page occupied by another instance, or a Page for a
// multi-instance view leaves the source exactly as it was.
func (r *Registry) Move(id string, target domainplugin.Placement) (*Instance, error) {
	if r == nil {
		return nil, ErrClosed
	}
	if !target.Valid() {
		return nil, fmt.Errorf("%w: %s", ErrPlacementDenied, target)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	instance, ok := r.instances[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownInstance, id)
	}
	if instance.isClosed() {
		return nil, ErrInstanceClosed
	}
	if !instance.contribution.Allows(target) {
		return nil, fmt.Errorf("%w: %s for %s", ErrPlacementDenied, target, instance.viewID)
	}
	if target == instance.Placement() {
		if target == domainplugin.PlacementPage {
			r.pages[instance.id] = instance
		}
		return instance, nil
	}
	instance.setPlacement(target)
	if target == domainplugin.PlacementPage {
		r.pages[instance.id] = instance
	} else if r.pages[instance.id] == instance {
		delete(r.pages, instance.id)
	}
	return instance, nil
}

// Duplicate creates an independent instance of a multi-instance view. The new
// instance shares the view and context but copies no state. target may be
// empty to use the source's placement.
func (r *Registry) Duplicate(id string, target domainplugin.Placement) (*Instance, error) {
	if r == nil {
		return nil, ErrClosed
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	source, ok := r.instances[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownInstance, id)
	}
	if source.isClosed() {
		return nil, ErrInstanceClosed
	}
	if !source.contribution.Instances.Multi() {
		return nil, fmt.Errorf("%w: %s", ErrDuplicateSingleton, source.viewID)
	}
	if target == "" {
		target = source.Placement()
	}
	if !target.Valid() || !source.contribution.Allows(target) {
		return nil, fmt.Errorf("%w: %s for %s", ErrPlacementDenied, target, source.viewID)
	}
	registeredView := r.contributions[source.viewID]
	if registeredView == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnknownView, source.viewID)
	}
	instance := &Instance{
		registry:     r,
		id:           r.nextInstanceID(),
		viewID:       source.viewID,
		contextKey:   source.contextKey,
		contribution: source.contribution,
		placement:    target,
	}
	r.instances[instance.id] = instance
	if target == domainplugin.PlacementPage {
		r.pages[instance.id] = instance
	}
	registeredView.instances[instance] = true
	return instance, nil
}

// PageInstance returns one instance occupying a view's Page slot. A
// multi-instance Page may have several; use PageInstances to enumerate them.
func (r *Registry) PageInstance(viewID string) (*Instance, bool) {
	instances := r.PageInstances(viewID)
	if len(instances) == 0 {
		return nil, false
	}
	return instances[0], true
}

// PageInstances returns every live instance occupying a view's Page slots,
// ordered by instance id.
func (r *Registry) PageInstances(viewID string) []*Instance {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Instance, 0, len(r.pages))
	for _, instance := range r.pages {
		if instance.viewID == viewID && !instance.isClosed() {
			out = append(out, instance)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// SingletonForContext returns the live singleton instance for a view and
// context. The context is normalized the same way Open normalizes it, so an
// empty key finds the app-wide instance. Multi-instance contributions have no
// singleton entry.
func (r *Registry) SingletonForContext(viewID, contextKey string) (*Instance, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if registeredView := r.contributions[viewID]; registeredView != nil {
		if normalized, err := normalizeContext(registeredView.contribution, contextKey); err == nil {
			contextKey = normalized
		}
	}
	instance := r.singletons[singletonKey(viewID, contextKey)]
	if instance == nil || instance.isClosed() {
		return nil, false
	}
	return instance, true
}

// Instance returns one live instance by id.
func (r *Registry) Instance(id string) (*Instance, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	instance, ok := r.instances[id]
	return instance, ok
}

// Instances returns every live instance.
func (r *Registry) Instances() []*Instance {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Instance, 0, len(r.instances))
	for _, instance := range r.instances {
		out = append(out, instance)
	}
	return out
}

// Close closes every instance and rejects later registrations and opens.
func (r *Registry) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	instances := make([]*Instance, 0, len(r.instances))
	for _, instance := range r.instances {
		instances = append(instances, instance)
	}
	r.instances = make(map[string]*Instance)
	r.singletons = make(map[string]*Instance)
	r.pages = make(map[string]*Instance)
	r.issued = make(map[string]bool)
	r.contributions = make(map[string]*registered)
	r.mu.Unlock()
	for _, instance := range instances {
		instance.close()
	}
}

// Instance is one live presentation for a fixed view and context. Its identity
// and context never change; only the bounded restore state may move.
type Instance struct {
	registry     *Registry
	id           string
	viewID       string
	contextKey   string
	contribution Contribution
	placement    domainplugin.Placement

	mu     sync.Mutex
	state  []byte
	closed bool
}

// ID returns the stable instance identity. It survives a move between
// placements.
func (i *Instance) ID() string { return i.id }

// ViewID returns the qualified view id.
func (i *Instance) ViewID() string { return i.viewID }

// ContextKey returns the context fixed at creation.
func (i *Instance) ContextKey() string { return i.contextKey }

// Title returns the contribution's host display title in the current host
// locale, with the manifest literal as the fallback.
func (i *Instance) Title() string {
	if i == nil {
		return ""
	}
	return i.registry.localizeTitle(i.contribution.Owner,
		i.contribution.TitleKey, i.contribution.Title)
}

// Owner returns the owning plugin identity.
func (i *Instance) Owner() Owner { return i.contribution.Owner }

// Contribution returns the declaration that created the instance.
func (i *Instance) Contribution() Contribution { return copyContribution(i.contribution) }

// Placement returns the current placement.
func (i *Instance) Placement() domainplugin.Placement {
	if i == nil {
		return ""
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.placement
}

func (i *Instance) setPlacement(placement domainplugin.Placement) {
	i.mu.Lock()
	i.placement = placement
	i.mu.Unlock()
}

// Descriptor returns the bounded restore descriptor for this instance.
func (i *Instance) Descriptor() domainworkspace.ViewPaneDescriptor {
	i.mu.Lock()
	defer i.mu.Unlock()
	return domainworkspace.ViewPaneDescriptor{
		InstanceID: i.id,
		ViewID:     i.viewID,
		ContextKey: i.contextKey,
		Placement:  domainworkspace.ViewPlacement(i.placement),
		State:      append([]byte(nil), i.state...),
	}
}

// State returns a copy of the bounded restore state.
func (i *Instance) State() []byte {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]byte(nil), i.state...)
}

// SetState replaces the restore state. State above the 64 KiB cap is rejected
// and leaves the previous value.
func (i *Instance) SetState(state []byte) error {
	if i == nil {
		return ErrInstanceClosed
	}
	if len(state) > domainworkspace.MaxViewStateBytes {
		return ErrStateTooLarge
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		return ErrInstanceClosed
	}
	i.state = append([]byte(nil), state...)
	return nil
}

// Closed reports whether the instance was disposed.
func (i *Instance) Closed() bool {
	if i == nil {
		return true
	}
	return i.isClosed()
}

func (i *Instance) isClosed() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.closed
}

// Close disposes the instance and removes it from the registry. It is
// idempotent.
func (i *Instance) Close() error {
	if i == nil {
		return nil
	}
	if i.registry != nil {
		i.registry.remove(i)
	}
	i.close()
	return nil
}

func (i *Instance) close() {
	i.mu.Lock()
	i.closed = true
	i.mu.Unlock()
}

func (r *Registry) remove(instance *Instance) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.instances[instance.id]; !ok {
		return
	}
	delete(r.instances, instance.id)
	if !instance.contribution.Instances.Multi() {
		key := singletonKey(instance.viewID, instance.contextKey)
		if r.singletons[key] == instance {
			delete(r.singletons, key)
		}
	}
	delete(r.pages, instance.id)
	if registeredView := r.contributions[instance.viewID]; registeredView != nil {
		delete(registeredView.instances, instance)
	}
}

func singletonKey(viewID, contextKey string) string {
	return viewID + "\x00" + contextKey
}

func copyContribution(contribution Contribution) Contribution {
	contribution.Placements = append([]domainplugin.Placement(nil), contribution.Placements...)
	contribution.Bridge = append([]string(nil), contribution.Bridge...)
	return contribution
}
