package plugin

import "strings"

// Process artifacts are identified by a SHA-256 digest. The canonical spelling
// is lowercase hexadecimal without a prefix; a grant and a launch may both
// accept the "sha256:" spelling and compare the canonical form.

// NormalizeArtifactDigest returns the canonical lowercase hex form of a SHA-256
// artifact digest and reports whether the value is one.
func NormalizeArtifactDigest(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if prefix, rest, ok := strings.Cut(value, ":"); ok {
		if !strings.EqualFold(prefix, "sha256") {
			return "", false
		}
		value = rest
	}
	value = strings.ToLower(value)
	if len(value) != 64 {
		return "", false
	}
	for _, digit := range value {
		if !(digit >= '0' && digit <= '9') && !(digit >= 'a' && digit <= 'f') {
			return "", false
		}
	}
	return value, true
}
