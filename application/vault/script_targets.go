package vault

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// ConnectScriptRefError reports a script id that host_connect_scripts_set
// cannot queue. NotFound marks an id with no record; the zero value marks a
// record that exists but is not an onConnect script.
type ConnectScriptRefError struct {
	ScriptID string
	NotFound bool
}

func (e *ConnectScriptRefError) Error() string {
	if e.NotFound {
		return fmt.Sprintf("Script %q was not found.", e.ScriptID)
	}
	return fmt.Sprintf("Script %q is not an onConnect automation script.", e.ScriptID)
}

// UpdateScript replaces a script's editable fields. The merged draft is
// validated as a whole, and an onConnect script's target, trigger, and
// all-hosts changes are propagated to Host connect queues.
func (s *Service) UpdateScript(ctx context.Context, id string, draft domainvault.ScriptDraft) (domainvault.Snippet, error) {
	if s.snippets == nil {
		return domainvault.Snippet{}, unsupported(ErrSnippetsUnavailable)
	}
	existing, err := s.GetScript(ctx, id)
	if err != nil {
		return domainvault.Snippet{}, err
	}
	normalized, err := domainvault.NormalizeScriptDraft(draft)
	if err != nil {
		return domainvault.Snippet{}, invalid(err)
	}
	before := existing
	existing.Label = normalized.Label
	existing.Command = normalized.Command
	existing.Language = normalized.Language
	existing.Description = normalized.Description
	existing.Trigger = normalized.Trigger
	existing.TriggerPattern = normalized.TriggerPattern
	existing.Package = normalized.Package
	existing.Tags = normalized.Tags
	existing.Targets = normalized.Targets
	existing.TargetGroups = normalized.TargetGroups
	existing.TargetsAllHosts = normalized.TargetsAllHosts
	existing.NoAutoRun = normalized.NoAutoRun
	existing.MultiLineRunMode = normalized.MultiLineRunMode
	existing.UpdatedAt = s.now()
	if err := s.snippets.SaveSnippet(ctx, existing); err != nil {
		return domainvault.Snippet{}, internal(err)
	}
	if err := s.syncConnectScriptQueues(ctx, before, existing); err != nil {
		return domainvault.Snippet{}, err
	}
	return existing, nil
}

// syncConnectScriptQueues keeps Host connect queues consistent with an
// onConnect script's explicit scope, mirroring the original's snippet agent
// operations: a script that stops being onConnect or becomes all-hosts leaves
// every queue, and an explicit target change adds/removes it on the affected
// Hosts. Host Group targets stay dynamic and are never copied into queues.
func (s *Service) syncConnectScriptQueues(ctx context.Context, before, after domainvault.Snippet) error {
	if s.repo == nil {
		return nil
	}
	scriptID := after.ID
	hosts, err := s.repo.List(ctx)
	if err != nil {
		return internal(err)
	}
	now := s.now()

	if after.EffectiveTrigger() != domainvault.ScriptTriggerOnConnect || after.TargetsAllHosts {
		for _, host := range hosts {
			pruned, changed := domainvault.RemoveConnectScriptID(host, scriptID)
			if !changed {
				continue
			}
			pruned.UpdatedAt = now
			if err := s.repo.Save(ctx, pruned); err != nil {
				return internal(err)
			}
		}
		return nil
	}

	// Group matches are resolved against the latest inventory at connect
	// time, so only explicit target edits reconcile a Host's queue.
	if sameHostIDSet(before.Targets, after.Targets) {
		return nil
	}
	oldTargets := hostIDSet(before.Targets)
	newTargets := hostIDSet(after.Targets)
	for _, host := range hosts {
		_, wasTargeted := oldTargets[host.ID]
		_, isTargeted := newTargets[host.ID]
		switch {
		case isTargeted && !wasTargeted:
			added, changed := domainvault.AddConnectScriptID(host, scriptID)
			if !changed {
				continue
			}
			added.UpdatedAt = now
			if err := s.repo.Save(ctx, added); err != nil {
				return internal(err)
			}
		case wasTargeted && !isTargeted:
			pruned, changed := domainvault.RemoveConnectScriptID(host, scriptID)
			if !changed {
				continue
			}
			pruned.UpdatedAt = now
			if err := s.repo.Save(ctx, pruned); err != nil {
				return internal(err)
			}
		}
	}
	return nil
}

func hostIDSet(ids []model.HostID) map[model.HostID]struct{} {
	set := make(map[model.HostID]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

func sameHostIDSet(left, right []model.HostID) bool {
	if len(left) != len(right) {
		return false
	}
	seen := make(map[model.HostID]bool, len(left))
	for _, id := range left {
		seen[id] = true
	}
	for _, id := range right {
		if !seen[id] {
			return false
		}
	}
	return true
}

// HostConnectScripts returns a Host's pruned explicit queue and the effective
// connect sequence resolved against the latest Vault.
func (s *Service) HostConnectScripts(ctx context.Context, hostID model.HostID) (
	[]string, []domainvault.Snippet, error) {

	if s.repo == nil {
		return nil, nil, unsupported(errors.New("host storage is unavailable"))
	}
	host, err := s.repo.Get(ctx, hostID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, internal(err)
	}
	scripts, err := s.ListScripts(ctx)
	if err != nil {
		return nil, nil, err
	}
	return domainvault.PruneConnectScriptIDs(host, scripts),
		domainvault.ResolveConnectScripts(host, scripts), nil
}

// SetHostConnectScripts validates that every id is an existing onConnect
// script, trims and dedupes preserving order, then writes the Host queue
// verbatim. It never rewrites the scripts' own targets.
func (s *Service) SetHostConnectScripts(ctx context.Context, hostID model.HostID,
	ids []string) ([]string, error) {

	if s.snippets == nil {
		return nil, unsupported(ErrSnippetsUnavailable)
	}
	if s.repo == nil {
		return nil, unsupported(errors.New("host storage is unavailable"))
	}
	host, err := s.repo.Get(ctx, hostID)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, internal(err)
	}
	normalized := normalizeConnectScriptIDs(ids)
	if len(normalized) > 0 {
		snippets, err := s.snippets.ListSnippets(ctx)
		if err != nil {
			return nil, internal(err)
		}
		byID := make(map[string]domainvault.Snippet, len(snippets))
		for _, snippet := range snippets {
			byID[snippet.ID] = snippet
		}
		for _, id := range normalized {
			snippet, ok := byID[id]
			if !ok {
				return nil, &ConnectScriptRefError{ScriptID: id, NotFound: true}
			}
			if !snippet.IsScript() ||
				snippet.EffectiveTrigger() != domainvault.ScriptTriggerOnConnect {
				return nil, &ConnectScriptRefError{ScriptID: id}
			}
		}
	}
	host.ConnectScriptIDs = normalized
	host.UpdatedAt = s.now()
	if err := s.repo.Save(ctx, host); err != nil {
		return nil, internal(err)
	}
	return normalized, nil
}

func normalizeConnectScriptIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
