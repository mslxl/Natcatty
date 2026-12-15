package plugin

import (
	"context"
	"sort"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

type vaultSectionCatalogCache struct {
	Digest   string
	Catalogs domainplugin.Catalogs
}

// VaultSections returns the host-owned navigation catalog. Approved descriptors
// come from persisted records; a newly discovered package contributes only a
// disabled needs-approval row. Status is derived from live state.
func (m *Manager) VaultSections(ctx context.Context) []domainplugin.VaultSectionEntry {
	if m == nil || m.appDirectory == nil {
		return nil
	}
	entries, err := m.appDirectoryEntries(ctx)
	if err != nil {
		return nil
	}
	records, err := m.appDirectoryStateRecords(ctx)
	if err != nil {
		return nil
	}
	byID := make(map[string]AppDirectoryEntry, len(entries))
	for _, entry := range entries {
		if _, exists := byID[entry.ID]; !exists {
			byID[entry.ID] = entry
		}
	}
	resolveTitle := func(pluginID, key, literal string) string {
		if key == "" {
			return literal
		}
		entry, ok := byID[pluginID]
		if !ok || m.catalogSource == nil {
			if m.services != nil {
				return m.Localize(PluginRef{
					ID: pluginID, Source: domainplugin.SourceAppDirectory,
				}, key, literal)
			}
			return literal
		}
		m.vaultCatalogMu.Lock()
		cached, found := m.vaultCatalogs[pluginID]
		m.vaultCatalogMu.Unlock()
		if !found || cached.Digest != entry.Digest {
			loaded, err := m.catalogSource.LoadCatalogs(entry.Directory,
				entry.Manifest.DefaultLocale)
			if err != nil {
				return literal
			}
			cached = vaultSectionCatalogCache{Digest: entry.Digest, Catalogs: loaded}
			m.vaultCatalogMu.Lock()
			if m.vaultCatalogs == nil {
				m.vaultCatalogs = make(map[string]vaultSectionCatalogCache)
			}
			m.vaultCatalogs[pluginID] = cached
			m.vaultCatalogMu.Unlock()
		}
		if m.services != nil {
			return cached.Catalogs.Resolve(m.services.Locale(), key, literal).Text
		}
		return literal
	}
	var catalog []domainplugin.VaultSectionEntry
	seen := make(map[string]bool)
	add := func(pluginID string, sections []domainplugin.VaultSection,
		status domainplugin.VaultSectionStatus, reason string) {
		for _, section := range sections {
			entry := domainplugin.VaultSectionEntry{
				ID:        domainplugin.QualifiedVaultSectionID(pluginID, section.ID),
				PluginID:  pluginID,
				SectionID: section.ID,
				ViewID:    domainplugin.QualifiedViewID(pluginID, section.View),
				Title:     resolveTitle(pluginID, section.TitleKey, section.Title),
				TitleKey:  section.TitleKey,
				Icon:      section.Icon,
				Order:     section.EffectiveOrder(),
				Status:    status,
				Reason:    reason,
			}
			if seen[entry.ID] {
				continue
			}
			seen[entry.ID] = true
			catalog = append(catalog, entry)
		}
	}
	for id, record := range records {
		status := domainplugin.VaultSectionDisabled
		reason := record.Reason
		if record.Enabled {
			entry, present := byID[id]
			switch {
			case !present:
				status = domainplugin.VaultSectionUnavailable
				reason = "package is missing"
			case entry.Digest != record.PackageSHA256:
				status = domainplugin.VaultSectionUnavailable
				reason = "package update needs approval"
			default:
				status = domainplugin.VaultSectionUnavailable
				reason = "plugin is not active"
				if fiber, live := m.appDirectoryFiber(id); live &&
					fiber.State() == domainplugin.StateActive {
					status = domainplugin.VaultSectionActive
					reason = ""
				}
			}
		}
		add(id, record.VaultSections, status, reason)
	}
	for id, entry := range byID {
		if _, approved := records[id]; approved {
			continue
		}
		// A first-discovery row can explain the section before consent, but
		// never opens guest code.
		add(id, entry.Manifest.Contributions.VaultSections,
			domainplugin.VaultSectionDisabled, "needs approval")
	}
	sort.SliceStable(catalog, func(left, right int) bool {
		if catalog[left].Order != catalog[right].Order {
			return catalog[left].Order < catalog[right].Order
		}
		return catalog[left].ID < catalog[right].ID
	})
	return catalog
}
