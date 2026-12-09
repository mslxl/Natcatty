package vault

// AddConnectScriptID appends a script id to a Host's ordered onConnect queue
// when it is not already there. It reports whether the queue changed. An empty
// script id is ignored.
func AddConnectScriptID(host Host, scriptID string) (Host, bool) {
	if scriptID == "" {
		return host, false
	}
	for _, id := range host.ConnectScriptIDs {
		if id == scriptID {
			return host, false
		}
	}
	host.ConnectScriptIDs = append(host.ConnectScriptIDs, scriptID)
	return host, true
}

// PruneConnectScriptIDs returns a Host's explicit queue reduced to ids that
// still resolve to a script-kind, onConnect record. Duplicates are dropped and
// the first position is kept.
func PruneConnectScriptIDs(host Host, scripts []Snippet) []string {
	if len(host.ConnectScriptIDs) == 0 {
		return nil
	}
	onConnect := connectScriptsByID(scripts)
	seen := make(map[string]bool, len(host.ConnectScriptIDs))
	kept := make([]string, 0, len(host.ConnectScriptIDs))
	for _, id := range host.ConnectScriptIDs {
		if seen[id] {
			continue
		}
		if _, ok := onConnect[id]; !ok {
			continue
		}
		seen[id] = true
		kept = append(kept, id)
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// ResolveConnectScripts returns the effective onConnect sequence for a Host:
// global all-hosts scripts in Vault order, then dynamic Host Group matches in
// Vault order, then the explicit Host queue in its own order. A script id is
// emitted once, at its first position. Scripts is expected to be Vault order.
func ResolveConnectScripts(host Host, scripts []Snippet) []Snippet {
	onConnect := connectScriptsByID(scripts)
	if len(onConnect) == 0 {
		return nil
	}
	resolved := make([]Snippet, 0, len(onConnect))
	seen := make(map[string]bool, len(onConnect))
	add := func(script Snippet) {
		if script.ID == "" || seen[script.ID] {
			return
		}
		seen[script.ID] = true
		resolved = append(resolved, script)
	}

	target := SnippetTargetHost{ID: host.ID, Group: host.Group}
	for _, script := range scripts {
		if candidate, ok := onConnect[script.ID]; ok && candidate.TargetsAllHosts {
			add(candidate)
		}
	}
	for _, script := range scripts {
		candidate, ok := onConnect[script.ID]
		if !ok || candidate.TargetsAllHosts {
			continue
		}
		if SnippetTargetsHostGroup(candidate, target) {
			add(candidate)
		}
	}
	for _, id := range PruneConnectScriptIDs(host, scripts) {
		add(onConnect[id])
	}
	if len(resolved) == 0 {
		return nil
	}
	return resolved
}

func connectScriptsByID(scripts []Snippet) map[string]Snippet {
	byID := make(map[string]Snippet, len(scripts))
	for _, script := range scripts {
		if !script.IsScript() || script.EffectiveTrigger() != ScriptTriggerOnConnect {
			continue
		}
		byID[script.ID] = script
	}
	return byID
}
