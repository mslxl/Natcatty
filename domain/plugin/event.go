package plugin

// EventType is a member of the closed, versioned host event vocabulary.
// Plugins subscribe to concrete types through the events.subscribe
// permission; an unknown name never becomes an event.
type EventType string

const (
	// EventHostChanged is the legacy Host record notification. It remains in
	// the closed vocabulary for older subscribers, but the Vault record layer
	// does not publish it and its payload has no changed-field information.
	// Use EventHostsChanged for create, update, and rename notifications.
	EventHostChanged EventType = "host.changed"
	// EventHostsChanged reports that one Host record was created or updated.
	// The payload carries the stable Host id, its display label, the changed
	// field names, and whether the record was newly created. It never carries
	// credentials or secret references.
	EventHostsChanged EventType = "hosts.changed"
	// EventHostsDeleted reports that one Host record was removed. The payload
	// carries the stable Host id and its last display label.
	EventHostsDeleted EventType = "hosts.deleted"
	// EventSessionState reports a Session lifecycle change.
	EventSessionState EventType = "session.state"
	// EventTerminalExit reports that a Session's terminal exited.
	EventTerminalExit EventType = "terminal.exit"
	// EventVaultChanged reports a vault record change.
	EventVaultChanged EventType = "vault.changed"
	// EventPluginLifecycle reports plugin activation and unload changes.
	EventPluginLifecycle EventType = "plugin.lifecycle"
	// EventNotificationAction reports that the user chose a notification
	// action. The payload carries the notification and action IDs.
	EventNotificationAction EventType = "notification.action"
	// EventSettingsChanged reports a host settings change.
	EventSettingsChanged EventType = "settings.changed"
	// EventLocaleChanged reports a host locale change.
	EventLocaleChanged EventType = "locale_changed"
	// EventServiceChanged reports a cross-plugin service binding change: an
	// optional injection bound or unbound, or a dynamic service appeared or
	// disappeared. It is targeted at the affected consumer.
	EventServiceChanged EventType = "service.changed"
	// EventDataProfileDeleted reports that one data profile was removed. The
	// payload carries the profile ID; it never carries a field value or a
	// secret reference.
	EventDataProfileDeleted EventType = "data_profiles.deleted"
	// EventGap is a host-generated event emitted by a subscription when its
	// bounded queue dropped older events of one type.
	EventGap EventType = "events.gap"
)

// DataProfileDeletedEvent is the payload of EventDataProfileDeleted. It
// carries the removed profile ID and nothing else: no field value, secret
// reference, or provider definition.
type DataProfileDeletedEvent struct {
	ProfileID string `json:"profile_id"`
}

// HostChangedEvent is the payload of EventHostsChanged. Changed names the
// top-level Host record fields that differ, using their JSON field names.
type HostChangedEvent struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Created bool     `json:"created,omitempty"`
	Changed []string `json:"changed,omitempty"`
}

// HostDeletedEvent is the payload of EventHostsDeleted.
type HostDeletedEvent struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

var eventTypes = []EventType{
	EventHostChanged,
	EventHostsChanged,
	EventHostsDeleted,
	EventSessionState,
	EventTerminalExit,
	EventVaultChanged,
	EventPluginLifecycle,
	EventNotificationAction,
	EventSettingsChanged,
	EventLocaleChanged,
	EventServiceChanged,
	EventDataProfileDeleted,
	EventGap,
}

// EventTypes returns the closed event vocabulary in stable order.
func EventTypes() []EventType {
	return append([]EventType(nil), eventTypes...)
}

// EventTypeByName reports whether name belongs to the closed vocabulary.
func EventTypeByName(name string) (EventType, bool) {
	for _, event := range eventTypes {
		if string(event) == name {
			return event, true
		}
	}
	return "", false
}

// IsKnownEventType reports whether name is a declared event type.
func IsKnownEventType(name string) bool {
	_, ok := EventTypeByName(name)
	return ok
}
