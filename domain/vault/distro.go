package vault

import (
	"regexp"
	"strings"
)

var (
	osReleaseID = regexp.MustCompile(`(?im)^ID="?([\w-]+)"?\s*$`)
	unameOS     = regexp.MustCompile(`(?im)^(Linux|Darwin|FreeBSD)\b`)
)

var sshBannerDistros = []struct {
	pattern *regexp.Regexp
	distro  string
}{
	{regexp.MustCompile(`(?i)^Cisco[-_]`), "cisco"},
	{regexp.MustCompile(`(?i)^CiscoIOS_`), "cisco"},
	{regexp.MustCompile(`(?i)^CISCO_WLC\b`), "cisco"},
	{regexp.MustCompile(`(?i)^NetScreen\b`), "juniper"},
	{regexp.MustCompile(`^HUAWEI[-_]`), "huawei"},
	{regexp.MustCompile(`^VRP-`), "huawei"},
	{regexp.MustCompile(`(?i)^H3C[-_\s]`), "h3c"},
	{regexp.MustCompile(`(?i)^Comware-`), "h3c"},
	{regexp.MustCompile(`(?i)^3Com\s*OS`), "h3c"},
	{regexp.MustCompile(`(?i)^mpSSH_`), "hpe"},
	{regexp.MustCompile(`(?i)^ROSSSH\b`), "mikrotik"},
	{regexp.MustCompile(`(?i)^FortiSSH_`), "fortinet"},
	{regexp.MustCompile(`(?i)^PaloAltoNetworks[_-]`), "paloalto"},
	{regexp.MustCompile(`(?i)^Zyxel\s*SSH`), "zyxel"},
	{regexp.MustCompile(`(?i)^RGOS_SSH\b`), "ruijie"},
}

var networkDistros = map[string]bool{
	"cisco": true, "juniper": true, "huawei": true, "h3c": true,
	"hpe": true, "mikrotik": true, "fortinet": true, "paloalto": true,
	"zyxel": true, "ruijie": true,
}

// NormalizeDistro maps an OS name, os-release ID, or detected vendor onto the
// avatar ID the bundled logo set uses. An unknown value is empty; Linux
// distributions without their own logo fall back to the generic Linux tile.
func NormalizeDistro(value string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return ""
	}
	switch {
	case v == "darwin" || v == "macos" || v == "mac os" || v == "mac os x" ||
		strings.Contains(v, "darwin kernel") || strings.Contains(v, "macos") ||
		strings.Contains(v, "mac os"):
		return "macos"
	case v == "windows" || v == "win32" || strings.HasPrefix(v, "openssh_for_windows"):
		return "windows"
	case strings.Contains(v, "freebsd"):
		return "freebsd"
	case strings.Contains(v, "ubuntu"):
		return "ubuntu"
	case strings.Contains(v, "debian"):
		return "debian"
	case strings.Contains(v, "centos"):
		return "centos"
	case strings.Contains(v, "rocky"):
		return "rocky"
	case strings.Contains(v, "fedora"):
		return "fedora"
	case strings.Contains(v, "arch") || strings.Contains(v, "manjaro"):
		return "arch"
	case strings.Contains(v, "alpine"):
		return "alpine"
	case strings.Contains(v, "amzn") || strings.Contains(v, "amazon") || strings.Contains(v, "aws"):
		return "amazon"
	case strings.Contains(v, "opensuse") || strings.Contains(v, "suse") || strings.Contains(v, "sles"):
		return "opensuse"
	case strings.Contains(v, "red hat") || strings.Contains(v, "redhat") || strings.Contains(v, "rhel"):
		return "redhat"
	case strings.Contains(v, "almalinux"):
		return "almalinux"
	case strings.Contains(v, "oracle"):
		return "oracle"
	case strings.Contains(v, "kali"):
		return "kali"
	case strings.Contains(v, "openeuler") || strings.Contains(v, "open euler"):
		return "openeuler"
	case strings.Contains(v, "alinux") || strings.Contains(v, "aliyun") ||
		strings.Contains(v, "alibaba cloud"):
		return "alinux"
	case networkDistros[v]:
		return v
	case v == "linux" || strings.Contains(v, "linux"):
		return "linux"
	default:
		return ""
	}
}

// DistroFromSSHVersion identifies a peer from its SSH software banner. Most
// POSIX servers use a generic OpenSSH or Dropbear banner, so an empty result
// means the caller should fall back to an os-release probe.
func DistroFromSSHVersion(remoteVersion string) string {
	software := strings.TrimSpace(remoteVersion)
	for _, prefix := range []string{"SSH-2.0-", "SSH-1.99-"} {
		if strings.HasPrefix(software, prefix) {
			software = strings.TrimPrefix(software, prefix)
			break
		}
	}
	if software == "" {
		return ""
	}
	lower := strings.ToLower(software)
	if strings.HasPrefix(lower, "openssh_for_windows") {
		rest := lower[len("openssh_for_windows"):]
		if rest == "" || strings.HasPrefix(rest, "_") {
			return "windows"
		}
	}
	if software == "-" {
		return "huawei"
	}
	for _, candidate := range sshBannerDistros {
		if candidate.pattern.MatchString(software) {
			return candidate.distro
		}
	}
	return ""
}

// DistroFromOSProbe parses the output of
// "cat /etc/os-release 2>/dev/null || uname -a". An os-release ID confirms
// Linux even when no dedicated logo exists for that distribution.
func DistroFromOSProbe(output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}
	if match := osReleaseID.FindStringSubmatch(output); match != nil {
		if distro := NormalizeDistro(match[1]); distro != "" {
			return distro
		}
		return "linux"
	}
	if match := unameOS.FindStringSubmatch(output); match != nil {
		return NormalizeDistro(match[1])
	}
	return ""
}
