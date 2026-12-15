//go:build !ios && !android

package app

import (
	"context"
	"fmt"
	"sort"
	"sync"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

type pluginVaultSectionEntry struct {
	ref     appplugin.PluginRef
	key     uint64
	section domainplugin.VaultSection
}

// RegisterVaultSection publishes a section only while its plugin fiber is
// active and the referenced View is registered.
func (s *pluginSurface) RegisterVaultSection(ref appplugin.PluginRef,
	section domainplugin.VaultSection) (appplugin.Disposer, error) {
	id := domainplugin.QualifiedVaultSectionID(ref.ID, section.ID)
	viewID := domainplugin.QualifiedViewID(ref.ID, section.View)

	s.mu.Lock()
	views := s.views
	s.mu.Unlock()
	if views == nil {
		return nil, fmt.Errorf("Vault section %q: the host has no view registry", id)
	}
	if _, ok := views.Contribution(viewID); !ok {
		return nil, fmt.Errorf("Vault section %q: view %q is not registered", id, viewID)
	}

	s.mu.Lock()
	for _, existing := range s.vaultSections {
		if domainplugin.QualifiedVaultSectionID(existing.ref.ID, existing.section.ID) == id {
			s.mu.Unlock()
			return nil, fmt.Errorf("Vault section %q is already registered", id)
		}
	}
	s.vaultSectionNext++
	key := s.vaultSectionNext
	s.vaultSections = append(s.vaultSections, pluginVaultSectionEntry{
		ref: ref, key: key, section: section,
	})
	s.mu.Unlock()
	s.changed()

	var once sync.Once
	return func(context.Context) error {
		once.Do(func() {
			s.mu.Lock()
			for index := range s.vaultSections {
				if s.vaultSections[index].key == key {
					s.vaultSections = append(s.vaultSections[:index], s.vaultSections[index+1:]...)
					break
				}
			}
			s.mu.Unlock()
			s.changed()
		})
		return nil
	}, nil
}

// VaultSections returns the sections registered by active plugins in display
// order. Unapproved, disabled, and unloaded plugins have no registration.
func (s *pluginSurface) VaultSections() []domainplugin.VaultSectionEntry {
	s.mu.Lock()
	registered := append([]pluginVaultSectionEntry(nil), s.vaultSections...)
	localize := s.localize
	s.mu.Unlock()

	entries := make([]domainplugin.VaultSectionEntry, 0, len(registered))
	for _, item := range registered {
		section := item.section
		title := section.Title
		if section.TitleKey != "" && localize != nil {
			title = localize(item.ref, section.TitleKey, title)
		}
		entries = append(entries, domainplugin.VaultSectionEntry{
			ID:        domainplugin.QualifiedVaultSectionID(item.ref.ID, section.ID),
			PluginID:  item.ref.ID,
			SectionID: section.ID,
			ViewID:    domainplugin.QualifiedViewID(item.ref.ID, section.View),
			Title:     title,
			TitleKey:  section.TitleKey,
			Icon:      section.Icon,
			Order:     section.EffectiveOrder(),
			Status:    domainplugin.VaultSectionActive,
		})
	}
	sort.SliceStable(entries, func(left, right int) bool {
		if entries[left].Order != entries[right].Order {
			return entries[left].Order < entries[right].Order
		}
		return entries[left].ID < entries[right].ID
	})
	return entries
}
