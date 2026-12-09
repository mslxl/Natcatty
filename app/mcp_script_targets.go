//go:build !ios && !android

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	appvault "github.com/mslxl/natcatty/application/vault"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// updateScript implements scripts_update: only present fields change, the
// merged record is validated, and the Vault service syncs onConnect queues.
func (e *mcpWriteExecutor) updateScript(ctx context.Context, tool string,
	arguments map[string]any) (map[string]any, error) {

	scriptID := strings.TrimSpace(stringParam(arguments, "scriptId"))
	if scriptID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "scriptId is required.")
	}
	existing, err := e.vault.GetScript(ctx, scriptID)
	if err != nil {
		return nil, e.scriptEditError(tool, scriptID, err)
	}
	draft := scriptDraftFromRecord(existing)
	if hasArg(arguments, "label") {
		draft.Label = stringParam(arguments, "label")
	}
	if hasArg(arguments, "content") {
		draft.Command = stringParam(arguments, "content")
	}
	if err := applyScriptArguments(arguments, &draft); err != nil {
		return nil, appmcp.InvalidArgumentError(tool, err.Error())
	}
	return e.saveScriptEdit(ctx, tool, scriptID, draft)
}

// setScriptTargets implements scripts_targets_set: the target scope is merged
// with the stored record when a field is omitted.
func (e *mcpWriteExecutor) setScriptTargets(ctx context.Context, tool string,
	arguments map[string]any) (map[string]any, error) {

	scriptID := strings.TrimSpace(stringParam(arguments, "scriptId"))
	if scriptID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "scriptId is required.")
	}
	existing, err := e.vault.GetScript(ctx, scriptID)
	if err != nil {
		return nil, e.scriptEditError(tool, scriptID, err)
	}
	draft := scriptDraftFromRecord(existing)
	if hasArg(arguments, "targets") {
		targets, err := scriptTargetsArg(arguments)
		if err != nil {
			return nil, appmcp.InvalidArgumentError(tool, err.Error())
		}
		draft.Targets = targets
	}
	if hasArg(arguments, "targetGroups") {
		groups, err := stringSliceArg(arguments, "targetGroups", true)
		if err != nil {
			return nil, appmcp.InvalidArgumentError(tool, err.Error())
		}
		draft.TargetGroups = groups
	}
	if hasArg(arguments, "targetsAllHosts") {
		value, err := boolArg(arguments, "targetsAllHosts")
		if err != nil {
			return nil, appmcp.InvalidArgumentError(tool, err.Error())
		}
		draft.TargetsAllHosts = value
	}
	return e.saveScriptEdit(ctx, tool, scriptID, draft)
}

// setHostConnectScripts implements host_connect_scripts_set: the Vault
// validates every id, trims and dedupes, and writes the queue verbatim.
func (e *mcpWriteExecutor) setHostConnectScripts(ctx context.Context, tool string,
	arguments map[string]any) (map[string]any, error) {

	hostID := strings.TrimSpace(stringParam(arguments, "hostId"))
	if hostID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "hostId is required.")
	}
	if !hasArg(arguments, "scriptIds") {
		return nil, appmcp.InvalidArgumentError(tool, "scriptIds is required.")
	}
	if raw, ok := arguments["scriptIds"].(string); ok && strings.TrimSpace(raw) == "" {
		return nil, appmcp.InvalidArgumentError(tool, "scriptIds is required.")
	}
	ids, err := stringSliceArg(arguments, "scriptIds", false)
	if err != nil {
		return nil, appmcp.InvalidArgumentError(tool, err.Error())
	}
	queue, err := e.vault.SetHostConnectScripts(ctx, model.HostID(hostID), ids)
	if err != nil {
		var ref *appvault.ConnectScriptRefError
		if errors.As(err, &ref) {
			if ref.NotFound {
				return nil, appmcp.NotFoundError(tool,
					fmt.Sprintf("Script %q was not found.", ref.ScriptID))
			}
			return nil, appmcp.InvalidArgumentError(tool, ref.Error())
		}
		if errors.Is(err, appvault.ErrNotFound) {
			return nil, appmcp.NotFoundError(tool,
				fmt.Sprintf("Host %q was not found.", hostID))
		}
		return nil, e.vaultToolError(tool, err)
	}
	return map[string]any{
		"ok": true, "hostId": hostID, "connectScriptIds": stringSlice(queue),
	}, nil
}

func (e *mcpWriteExecutor) saveScriptEdit(ctx context.Context, tool, scriptID string,
	draft domainvault.ScriptDraft) (map[string]any, error) {

	updated, err := e.vault.UpdateScript(ctx, scriptID, draft)
	if err != nil {
		if errors.Is(err, appvault.ErrNotFound) {
			return nil, appmcp.NotFoundError(tool,
				fmt.Sprintf("Script %q was not found.", scriptID))
		}
		return nil, e.scriptToolError(tool, err)
	}
	return map[string]any{"ok": true, "script": serializeScript(updated, true)}, nil
}

func (e *mcpWriteExecutor) scriptEditError(tool, scriptID string, err error) error {
	if errors.Is(err, appvault.ErrNotFound) {
		return appmcp.NotFoundError(tool,
			fmt.Sprintf("Script %q was not found.", scriptID))
	}
	return e.scriptToolError(tool, err)
}

// scriptDraftFromRecord seeds a merge from the stored script so an omitted
// field keeps its value.
func scriptDraftFromRecord(script domainvault.Snippet) domainvault.ScriptDraft {
	return domainvault.ScriptDraft{
		SnippetDraft: domainvault.SnippetDraft{
			Label:            script.Label,
			Command:          script.Command,
			Package:          script.Package,
			Tags:             append([]string(nil), script.Tags...),
			Targets:          append([]model.HostID(nil), script.Targets...),
			TargetGroups:     append([]string(nil), script.TargetGroups...),
			TargetsAllHosts:  script.TargetsAllHosts,
			NoAutoRun:        script.NoAutoRun,
			MultiLineRunMode: script.MultiLineRunMode,
		},
		Language:       script.Language,
		Description:    script.Description,
		Trigger:        script.EffectiveTrigger(),
		TriggerPattern: script.TriggerPattern,
	}
}

func scriptTargetsArg(arguments map[string]any) ([]model.HostID, error) {
	ids, err := stringSliceArg(arguments, "targets", true)
	if err != nil {
		return nil, err
	}
	converted := make([]model.HostID, 0, len(ids))
	for _, id := range ids {
		converted = append(converted, model.HostID(id))
	}
	return converted, nil
}
