package plugin

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

// Scheduled jobs are host-initiated dispatches of one declared plugin command
// with opaque payload data. The host assigns no product meaning to the payload:
// it stores and returns it byte-for-byte and never records it in audit.

// Missed-run policies decide what a job does when the host was not running at
// one or more scheduled times.
const (
	// MissedRunSkip drops every missed occurrence and resumes at the next
	// future time.
	MissedRunSkip = "skip"
	// MissedRunOnce runs one catch-up dispatch and then resumes the normal
	// cadence.
	MissedRunOnce = "run-once"
	// MissedRunCatchUp runs one dispatch per missed occurrence, bounded by the
	// host's catch-up limit.
	MissedRunCatchUp = "catch-up"
)

// ValidMissedRunPolicy reports whether policy is one of the closed values.
func ValidMissedRunPolicy(policy string) bool {
	switch policy {
	case MissedRunSkip, MissedRunOnce, MissedRunCatchUp:
		return true
	default:
		return false
	}
}

// ScheduleJobKind is the kind value of every ScheduleJobCommand.
const ScheduleJobKind = "schedule_job"

// Schedule target kinds. A command target dispatches the reserved schedule
// payload to the plugin's declared command. A view target opens or focuses the
// plugin's declared View and hands it the opaque payload as restore data.
const (
	ScheduleTargetCommand = "command"
	ScheduleTargetView    = "view"
)

// ValidScheduleTargetKind reports whether kind is one of the closed target
// kinds. The empty value means command for jobs persisted before target kinds
// existed.
func ValidScheduleTargetKind(kind string) bool {
	return kind == "" || kind == ScheduleTargetCommand || kind == ScheduleTargetView
}

const scheduleJobCommandPrefix = "schedule:"

// ScheduleJobCommand is the reserved dispatch payload of a scheduled job. The
// host encodes it as URL-safe base64 of a JSON object after the schedule:
// prefix; the guest routes it to the declared command and reads Payload as
// opaque data. It carries no credential and no host-owned material.
type ScheduleJobCommand struct {
	Kind    string `json:"kind"`
	JobID   string `json:"job_id"`
	Command string `json:"command"`
	// Payload is the guest-supplied opaque value. The host never interprets or
	// audits it.
	Payload string `json:"payload,omitempty"`
}

// EncodeScheduleJobCommand returns the reserved dispatch command.
func EncodeScheduleJobCommand(request ScheduleJobCommand) string {
	request.Kind = ScheduleJobKind
	raw, err := json.Marshal(request)
	if err != nil {
		return scheduleJobCommandPrefix
	}
	return scheduleJobCommandPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// ParseScheduleJobCommand decodes a reserved dispatch command.
func ParseScheduleJobCommand(command string) (ScheduleJobCommand, bool) {
	raw, ok := strings.CutPrefix(command, scheduleJobCommandPrefix)
	if !ok || raw == "" {
		return ScheduleJobCommand{}, false
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return ScheduleJobCommand{}, false
	}
	var request ScheduleJobCommand
	if err := json.Unmarshal(data, &request); err != nil {
		return ScheduleJobCommand{}, false
	}
	if request.Kind != ScheduleJobKind || request.JobID == "" || request.Command == "" {
		return ScheduleJobCommand{}, false
	}
	return request, true
}

// ValidScheduleCommand reports whether command is a plausible manifest-local
// command id. The container still rejects a command the manifest does not
// declare; this check keeps obviously invalid ids out of persisted jobs.
func ValidScheduleCommand(command string) bool {
	return commandIDPattern.MatchString(command)
}

// ScheduledJob is one persisted host-initiated timer job. PluginID is the
// owner; the opaque Payload is stored and returned byte-for-byte and never
// audited.
type ScheduledJob struct {
	ID       string `json:"id"`
	PluginID string `json:"plugin_id"`
	// TargetKind is command or view; empty means command for legacy jobs.
	TargetKind string `json:"target_kind,omitempty"`
	// Command is the target identifier: a declared command id for command
	// jobs, or a declared View id for view jobs. It stays named Command for
	// wire compatibility with pre-target-kind jobs.
	Command    string    `json:"command"`
	Payload    string    `json:"payload,omitempty"`
	IntervalMS int64     `json:"interval_ms"`
	MissedRun  string    `json:"missed_run"`
	NextRun    time.Time `json:"next_run"`
	CreatedAt  time.Time `json:"created_at"`
}
