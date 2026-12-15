package vault

import "time"

// FormatVaultTime renders the timestamp form the external tools exchange. It
// uses millisecond precision, matching the original's JavaScript Date JSON.
func FormatVaultTime(value time.Time) string {
	return value.UTC().Format("2006-01-02T15:04:05.000Z")
}
