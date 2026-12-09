package vault

import (
	"context"
	"errors"

	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// ListScripts returns every script-kind record in Vault order. Text Snippets
// are excluded.
func (s *Service) ListScripts(ctx context.Context) ([]domainvault.Snippet, error) {
	if s.snippets == nil {
		return nil, unsupported(ErrSnippetsUnavailable)
	}
	snippets, err := s.snippets.ListSnippets(ctx)
	if err != nil {
		return nil, internal(err)
	}
	scripts := make([]domainvault.Snippet, 0, len(snippets))
	for _, snippet := range snippets {
		if snippet.IsScript() {
			scripts = append(scripts, snippet)
		}
	}
	return scripts, nil
}

// GetScript returns one script-kind record. A text Snippet, an unknown id,
// and an empty id are all ErrNotFound: callers cannot tell a script that does
// not exist from another row kind.
func (s *Service) GetScript(ctx context.Context, id string) (domainvault.Snippet, error) {
	if s.snippets == nil {
		return domainvault.Snippet{}, unsupported(ErrSnippetsUnavailable)
	}
	if id == "" {
		return domainvault.Snippet{}, ErrNotFound
	}
	snippet, err := s.snippets.GetSnippet(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return domainvault.Snippet{}, ErrNotFound
	}
	if err != nil {
		return domainvault.Snippet{}, internal(err)
	}
	if !snippet.IsScript() {
		return domainvault.Snippet{}, ErrNotFound
	}
	return snippet, nil
}

// CreateScript validates and persists an automation script. It reuses the
// Snippet order, package, tag, and target rules and always stores kind=script.
func (s *Service) CreateScript(ctx context.Context, draft domainvault.ScriptDraft) (domainvault.Snippet, error) {
	if s.snippets == nil {
		return domainvault.Snippet{}, unsupported(ErrSnippetsUnavailable)
	}
	normalized, err := domainvault.NormalizeScriptDraft(draft)
	if err != nil {
		return domainvault.Snippet{}, invalid(err)
	}
	existing, err := s.snippets.ListSnippets(ctx)
	if err != nil {
		return domainvault.Snippet{}, internal(err)
	}
	now := s.now()
	script := domainvault.Snippet{
		ID:               s.newSnippetID(),
		Label:            normalized.Label,
		Command:          normalized.Command,
		Kind:             domainvault.SnippetKindScript,
		Language:         normalized.Language,
		Description:      normalized.Description,
		Trigger:          normalized.Trigger,
		TriggerPattern:   normalized.TriggerPattern,
		Package:          normalized.Package,
		Tags:             normalized.Tags,
		Targets:          normalized.Targets,
		TargetGroups:     normalized.TargetGroups,
		TargetsAllHosts:  normalized.TargetsAllHosts,
		NoAutoRun:        normalized.NoAutoRun,
		MultiLineRunMode: normalized.MultiLineRunMode,
		OrderKey:         nextSnippetOrder(existing),
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.snippets.SaveSnippet(ctx, script); err != nil {
		return domainvault.Snippet{}, internal(err)
	}
	return script, nil
}

// DeleteScript removes one script record and drops its id from every Host's
// ordered onConnect queue. A text Snippet or an unknown id is ErrNotFound.
func (s *Service) DeleteScript(ctx context.Context, id string) error {
	if s.snippets == nil {
		return unsupported(ErrSnippetsUnavailable)
	}
	script, err := s.GetScript(ctx, id)
	if err != nil {
		return err
	}
	if s.repo != nil {
		hosts, err := s.repo.List(ctx)
		if err != nil {
			return internal(err)
		}
		now := s.now()
		for _, host := range hosts {
			pruned, changed := domainvault.RemoveConnectScriptID(host, script.ID)
			if !changed {
				continue
			}
			pruned.UpdatedAt = now
			if err := s.repo.Save(ctx, pruned); err != nil {
				return internal(err)
			}
		}
	}
	if err := s.snippets.DeleteSnippet(ctx, script.ID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return internal(err)
	}
	return nil
}
