package vaultimport

import (
	"encoding/json"
	"strings"
)

// parseSnippetsJSON reads a portable Snippets document.
func parseSnippetsJSON(text string) Result {
	result := Result{Format: FormatSnippets}
	var document struct {
		Kind            string        `json:"kind"`
		Version         int           `json:"version"`
		SnippetPackages []string      `json:"snippetPackages"`
		Snippets        []jsonSnippet `json:"snippets"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(text, "\xef\xbb\xbf")), &document); err != nil {
		result.Issues = append(result.Issues, errorIssue(IssueInvalidJSON, 0, err.Error()))
		return result
	}
	if document.Kind != "" && document.Kind != KindSnippets {
		result.Issues = append(result.Issues, errorIssue(IssueUnsupportedEntry, 0, document.Kind))
		return result
	}
	if document.Version != 0 && document.Version != 1 {
		result.Issues = append(result.Issues, errorIssue(IssueUnsupportedEntry, 0, "version"))
		return result
	}
	family := &Family{SnippetPackages: append([]string(nil), document.SnippetPackages...)}
	for _, snippet := range document.Snippets {
		family.Snippets = append(family.Snippets, FamilySnippet{
			ID: snippet.ID, Label: strings.TrimSpace(snippet.Label),
			Command: snippet.Command, Package: strings.TrimSpace(snippet.Package),
			Tags:            append([]string(nil), snippet.Tags...),
			Targets:         normalizeTargetIDs(snippet.Targets),
			TargetGroups:    append([]string(nil), snippet.TargetGroups...),
			TargetsAllHosts: snippet.TargetsAllHosts, NoAutoRun: snippet.NoAutoRun,
			MultiLineMode:  snippet.MultiLineMode,
			VariableValues: cloneStringMap(snippet.VariableValues),
			Kind:           snippet.Kind, Language: snippet.Language,
			Description: snippet.Description, Trigger: snippet.Trigger,
			TriggerPattern: snippet.TriggerPattern,
		})
	}
	result.Family = family
	return result
}

// parseKeysJSON reads a portable SSH Keys document.
func parseKeysJSON(text string) Result {
	result := Result{Format: FormatKeys}
	var document struct {
		Kind    string    `json:"kind"`
		Version int       `json:"version"`
		Keys    []jsonKey `json:"keys"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(text, "\xef\xbb\xbf")), &document); err != nil {
		result.Issues = append(result.Issues, errorIssue(IssueInvalidJSON, 0, err.Error()))
		return result
	}
	if document.Kind != "" && document.Kind != KindKeys {
		result.Issues = append(result.Issues, errorIssue(IssueUnsupportedEntry, 0, document.Kind))
		return result
	}
	if document.Version != 0 && document.Version != 1 {
		result.Issues = append(result.Issues, errorIssue(IssueUnsupportedEntry, 0, "version"))
		return result
	}
	family := &Family{}
	for _, key := range document.Keys {
		family.Keys = append(family.Keys, FamilyKey{
			ID: key.ID, Label: strings.TrimSpace(key.Label), Type: key.Type,
			PublicKey: key.PublicKey, Certificate: key.Certificate,
			FilePath:   strings.TrimSpace(key.FilePath),
			PrivateKey: key.PrivateKey, Passphrase: key.Passphrase,
		})
	}
	result.Family = family
	return result
}
