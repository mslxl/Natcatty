//go:build !ios && !android

package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	appvault "github.com/mslxl/natcatty/application/vault"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// executeScripts implements the script management tools that share the Vault
// record space with Snippets. The run lifecycle tools stay unavailable until
// the script runtime ticket lands.
func (e *mcpWriteExecutor) executeScripts(ctx context.Context, tool string,
	arguments map[string]any) (map[string]any, error) {

	switch tool {
	case "scripts_create":
		return e.createScript(ctx, tool, arguments)
	case "scripts_delete":
		return e.deleteScript(ctx, tool, arguments)
	}
	return nil, appmcp.ToolUnavailableError(tool, "Unsupported script write.")
}

func (e *mcpWriteExecutor) createScript(ctx context.Context, tool string,
	arguments map[string]any) (map[string]any, error) {

	label := strings.TrimSpace(stringParam(arguments, "label"))
	if label == "" {
		return nil, appmcp.InvalidArgumentError(tool, "label is required.")
	}
	content := stringParam(arguments, "content")
	if strings.TrimSpace(content) == "" {
		return nil, appmcp.InvalidArgumentError(tool, "content is required.")
	}
	draft := domainvault.ScriptDraft{
		SnippetDraft: domainvault.SnippetDraft{Label: label, Command: content},
		Language:     domainvault.ScriptLanguageJavaScript,
		Description:  stringParam(arguments, "description"),
	}
	if err := applyScriptArguments(arguments, &draft); err != nil {
		return nil, appmcp.InvalidArgumentError(tool, err.Error())
	}
	if err := validateScriptTrigger(&draft); err != nil {
		return nil, appmcp.InvalidArgumentError(tool, err.Error())
	}
	script, err := e.vault.CreateScript(ctx, draft)
	if err != nil {
		return nil, e.scriptToolError(tool, err)
	}
	return map[string]any{"ok": true, "script": serializeScript(script, true)}, nil
}

func (e *mcpWriteExecutor) deleteScript(ctx context.Context, tool string,
	arguments map[string]any) (map[string]any, error) {

	scriptID := strings.TrimSpace(stringParam(arguments, "scriptId"))
	if scriptID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "scriptId is required.")
	}
	if err := e.vault.DeleteScript(ctx, scriptID); err != nil {
		if errors.Is(err, appvault.ErrNotFound) {
			return nil, appmcp.NotFoundError(tool,
				fmt.Sprintf("Script %q was not found.", scriptID))
		}
		return nil, e.scriptToolError(tool, err)
	}
	return map[string]any{"ok": true, "scriptId": scriptID}, nil
}

// applyScriptArguments reads the script subset of the catalog arguments.
// Unknown keys are ignored: scripts_create has no language input, and the
// text-only noAutoRun/multiLineRunMode switches do not apply to a script.
func applyScriptArguments(arguments map[string]any, draft *domainvault.ScriptDraft) error {
	if hasArg(arguments, "package") {
		draft.Package = stringParam(arguments, "package")
	}
	if hasArg(arguments, "description") {
		draft.Description = stringParam(arguments, "description")
	}
	if hasArg(arguments, "tags") {
		tags, err := stringSliceArg(arguments, "tags", true)
		if err != nil {
			return err
		}
		draft.Tags = tags
	}
	if hasArg(arguments, "targets") {
		ids, err := stringSliceArg(arguments, "targets", true)
		if err != nil {
			return err
		}
		converted := make([]model.HostID, 0, len(ids))
		for _, id := range ids {
			converted = append(converted, model.HostID(id))
		}
		draft.Targets = converted
	}
	if hasArg(arguments, "targetGroups") {
		groups, err := stringSliceArg(arguments, "targetGroups", true)
		if err != nil {
			return err
		}
		draft.TargetGroups = groups
	}
	if hasArg(arguments, "targetsAllHosts") {
		value, err := boolArg(arguments, "targetsAllHosts")
		if err != nil {
			return err
		}
		draft.TargetsAllHosts = value
	}
	if hasArg(arguments, "trigger") {
		draft.Trigger = domainvault.ScriptTrigger(strings.TrimSpace(stringParam(arguments, "trigger")))
	}
	if hasArg(arguments, "triggerPattern") {
		draft.TriggerPattern = stringParam(arguments, "triggerPattern")
	}
	return nil
}

// validateScriptTrigger applies the trigger enum and the onOutput pattern rule
// with the contract's exact messages.
func validateScriptTrigger(draft *domainvault.ScriptDraft) error {
	switch draft.Trigger {
	case "":
		draft.Trigger = domainvault.ScriptTriggerManual
	case domainvault.ScriptTriggerManual, domainvault.ScriptTriggerOnConnect,
		domainvault.ScriptTriggerOnOutput:
	default:
		return errors.New("trigger must be manual, onConnect, or onOutput.")
	}
	if draft.Trigger != domainvault.ScriptTriggerOnOutput {
		return nil
	}
	if strings.TrimSpace(draft.TriggerPattern) == "" {
		return errors.New("triggerPattern is required for onOutput.")
	}
	if _, err := regexp.Compile(draft.TriggerPattern); err != nil {
		return errors.New("triggerPattern must be a valid regular expression.")
	}
	return nil
}

// scriptToolError maps a Vault failure onto the tool contract's typed codes.
func (e *mcpWriteExecutor) scriptToolError(tool string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, appvault.ErrNotFound) {
		return appmcp.NotFoundError(tool, "Script was not found.")
	}
	var validation *domainvault.ValidationError
	if errors.As(err, &validation) {
		return appmcp.InvalidArgumentError(tool, scriptValidationMessage(validation))
	}
	return appmcp.ToolUnavailableError(tool, err.Error())
}

func scriptValidationMessage(validation *domainvault.ValidationError) string {
	switch {
	case validation.Field == domainvault.FieldSnippet && validation.Rule == domainvault.RuleRequired:
		return "label is required."
	case validation.Field == domainvault.FieldSnippetCommand && validation.Rule == domainvault.RuleRequired:
		return "content is required."
	case validation.Field == domainvault.FieldSnippetLanguage && validation.Rule == domainvault.RuleUnsupported:
		return "language must be javascript or python."
	case validation.Field == domainvault.FieldSnippetTrigger && validation.Rule == domainvault.RuleUnsupported:
		return "trigger must be manual, onConnect, or onOutput."
	case validation.Field == domainvault.FieldSnippetTriggerPattern && validation.Rule == domainvault.RuleRequired:
		return "triggerPattern is required for onOutput."
	case validation.Field == domainvault.FieldSnippetTriggerPattern && validation.Rule == domainvault.RuleInvalid:
		return "triggerPattern must be a valid regular expression."
	}
	return validation.Error()
}
