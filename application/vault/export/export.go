// Package vaultexport serializes Vault data into the portable formats the
// original application wrote. It has no application dependencies: callers
// supply records and credential plaintext, and it never reads the database,
// the filesystem, or the secret store.
//
// Every serializer is deterministic. Records are ordered by their stored order
// key and then identity, so exporting the same Vault twice produces identical
// bytes. CSV keeps the original fourteen-column order, appends the VNC and
// VNCPassword columns, and keeps marked fields so the ticket-24 importer can
// read an export back and an older reader can ignore the appended columns.
package vaultexport

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	domainconn "github.com/mslxl/natcatty/domain/connection"
	domainhistory "github.com/mslxl/natcatty/domain/history"
	"github.com/mslxl/natcatty/domain/markdown"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/domain/vaultimport"
)

// Format names one export format.
type Format string

const (
	// FormatJSON is the versioned Netcatty JSON document.
	FormatJSON Format = "netcatty_json"
	// FormatCSV is the Netcatty CSV Host inventory.
	FormatCSV Format = "csv"
	// FormatSnippets is the portable Snippets JSON document.
	FormatSnippets Format = "snippets"
	// FormatNotesMarkdown writes every Note as one Markdown document.
	FormatNotesMarkdown Format = "notes_markdown"
	// FormatNotesHTML writes every Note as one HTML document.
	FormatNotesHTML Format = "notes_html"
	// FormatNotesZIP writes one Markdown archive entry per Note.
	FormatNotesZIP Format = "notes_zip"
	// FormatKeys writes SSH Key metadata plus the public authorized_keys line,
	// and private material with IncludeSecrets.
	FormatKeys Format = "keys"
	// FormatThemes writes the appearance selection.
	FormatThemes Format = "themes"
	// FormatLogsJSON writes connection logs and command history as versioned
	// JSON.
	FormatLogsJSON Format = "logs_json"
	// FormatLogsCSV writes connection logs and command history as CSV.
	FormatLogsCSV Format = "logs_csv"
)

// Formats returns every format in menu order.
func Formats() []Format {
	return []Format{
		FormatJSON, FormatCSV, FormatSnippets,
		FormatNotesMarkdown, FormatNotesHTML, FormatNotesZIP,
		FormatKeys, FormatThemes, FormatLogsJSON, FormatLogsCSV,
	}
}

// Valid reports whether f is a supported export format.
func (f Format) Valid() bool {
	for _, candidate := range Formats() {
		if candidate == f {
			return true
		}
	}
	return false
}

// Extension returns the file extension a format writes, without the dot.
func (f Format) Extension() string {
	switch f {
	case FormatCSV, FormatLogsCSV:
		return "csv"
	case FormatSnippets, FormatKeys, FormatThemes, FormatLogsJSON:
		return "json"
	case FormatNotesMarkdown:
		return "md"
	case FormatNotesHTML:
		return "html"
	case FormatNotesZIP:
		return "zip"
	default:
		return "json"
	}
}

// Kind names are the versioned document markers. They match the original
// Snippets document and are new for the other families.
const (
	KindVault    = "netcatty.vault"
	KindSnippets = "netcatty.snippets"
	KindKeys     = "netcatty.keys"
	KindThemes   = "netcatty.themes"
	KindLogs     = "netcatty.logs"
	// Version is the document version every new export writes.
	Version = 1
)

// Host pairs a stored Host with the credential plaintext an export may need.
// The plaintext is empty when secrets are excluded or unreadable.
type Host struct {
	Host          domainvault.Host
	Password      string
	KeyPath       string
	Passphrase    string
	ProxyPassword string
	// VNCPassword is a VNC Host's password plaintext. It is a separate
	// credential from Password, the SSH password slot a VNC Host never uses.
	// It is populated only for a destructive export.
	VNCPassword string
	// TOTP is the Host authenticator URI plaintext. It is populated only for a
	// destructive export and is credential material.
	TOTP string
}

// Key pairs an SSH Key with its decrypted material.
type Key struct {
	Key        domainvault.Key
	PrivateKey string
	Passphrase string
}

// NetworkProfileSecrets is one Network Profile's credential plaintext for a
// destructive JSON export. PresharedKeys is keyed by the source peer ID. The
// values are populated only when Options.IncludeSecrets is set; the profile
// record's Has* markers remain the only credential information in an ordinary
// export.
type NetworkProfileSecrets struct {
	AuthKey       string
	PrivateKey    string
	PresharedKeys map[string]string
}

// Dataset is everything one export may serialize. A format uses the families
// it owns and ignores the rest.
type Dataset struct {
	Groups          []domainvault.Group
	Hosts           []Host
	Keys            []Key
	Identities      []domainvault.Identity
	ProxyProfiles   []domainvault.ProxyProfile
	NetworkProfiles []domainvault.NetworkProfile
	DataProfiles    []domainplugin.DataProfile
	KnownHosts      []domainconn.KnownHost
	Snippets        []domainvault.Snippet
	SnippetPackages []domainvault.SnippetPackage
	Notes           []domainvault.Note
	NoteGroups      []domainvault.NoteGroup
	Logs            []domainhistory.ConnectionLog
	// IdentityPasswords and ProxyProfilePasswords carry credential plaintext
	// for the profiles a JSON export restores. They are keyed by source id and
	// are populated only when secrets are included.
	IdentityPasswords     map[string]string
	ProxyProfilePasswords map[string]string
	// NetworkSecrets carries Network Profile credential plaintext keyed by
	// source profile ID. It is populated only when secrets are included.
	NetworkSecrets map[string]NetworkProfileSecrets
	// ActiveTheme is the appearance theme name the settings surface reports.
	ActiveTheme string
}

// Options configure one export.
type Options struct {
	// Title is the document title of a Notes HTML export. The application
	// passes the localized title; an empty value falls back to English.
	Title string
	// IncludeSecrets writes passwords, key passphrases, and private key
	// material in plaintext. Without it only non-secret metadata is written.
	IncludeSecrets bool
	// ExportedAt stamps the document. A zero value uses the current time, so
	// callers that compare bytes must set it.
	ExportedAt time.Time
}

func (o Options) exportedAt() string {
	when := o.ExportedAt
	if when.IsZero() {
		when = time.Now()
	}
	return when.UTC().Format(time.RFC3339)
}

// Export renders d in format.
func Export(d Dataset, format Format, opts Options) ([]byte, error) {
	content, _, err := ExportWithIssues(d, format, opts)
	return content, err
}

// IssueCode names why one row lost data the file cannot carry. It is data for
// the localized message, never display text.
type IssueCode string

const (
	// IssueJumpHopMissing means a Host's jump chain named a Host that is not
	// part of this export.
	IssueJumpHopMissing IssueCode = "jump_hop_missing"
	// IssueJumpHopUnrepresentable means one hop cannot be written as an
	// OpenSSH ProxyJump target (for example a telnet Host or an address that
	// would break the comma-separated grammar).
	IssueJumpHopUnrepresentable IssueCode = "jump_hop_unrepresentable"
)

// Issue is a non-fatal export warning tied to one row. The export is still
// written, but the named field is empty or absent. Host names the row and Hop
// names the jump Host that could not be carried.
type Issue struct {
	Host string
	Code IssueCode
	Hop  string
}

// ExportWithIssues renders d in format and reports every row that had to drop
// data the format cannot represent. Export is the same call for callers that
// only need the bytes.
func ExportWithIssues(d Dataset, format Format, opts Options) ([]byte, []Issue, error) {
	switch format {
	case FormatJSON:
		content, err := exportJSON(d, opts)
		return content, nil, err
	case FormatCSV:
		return exportCSV(d, opts)
	case FormatSnippets:
		content, err := exportSnippets(d, opts)
		return content, nil, err
	case FormatNotesMarkdown:
		return exportNotesMarkdown(d), nil, nil
	case FormatNotesHTML:
		return exportNotesHTML(d, opts), nil, nil
	case FormatNotesZIP:
		content, err := exportNotesZIP(d)
		return content, nil, err
	case FormatKeys:
		content, err := exportKeys(d, opts)
		return content, nil, err
	case FormatThemes:
		content, err := exportThemes(d, opts)
		return content, nil, err
	case FormatLogsJSON:
		content, err := exportLogsJSON(d, opts)
		return content, nil, err
	case FormatLogsCSV:
		return exportLogsCSV(d), nil, nil
	default:
		return nil, nil, fmt.Errorf("vaultexport: unknown format %q", format)
	}
}

// ---------------------------------------------------------------- JSON

type jsonDocument struct {
	Kind            string                     `json:"kind"`
	Version         int                        `json:"version"`
	ExportedAt      string                     `json:"exportedAt"`
	Groups          []domainvault.Group        `json:"groups"`
	Hosts           []jsonHost                 `json:"hosts"`
	Keys            []jsonKey                  `json:"keys"`
	Identities      []jsonIdentity             `json:"identities"`
	ProxyProfiles   []jsonProxyProfile         `json:"proxyProfiles"`
	NetworkProfiles []jsonNetworkProfile       `json:"networkProfiles"`
	DataProfiles    []domainplugin.DataProfile `json:"dataProfiles,omitempty"`
	KnownHosts      []jsonKnownHost            `json:"knownHosts"`
	Snippets        []jsonSnippet              `json:"snippets"`
	SnippetPackages []string                   `json:"snippetPackages"`
	Notes           []domainvault.Note         `json:"notes"`
	NoteGroups      []string                   `json:"noteGroups"`
}

// jsonIdentity adds the credential plaintext the domain Identity deliberately
// omits. It is written only with IncludeSecrets.
type jsonIdentity struct {
	domainvault.Identity
	Password string `json:"password,omitempty"`
}

// jsonProxyProfile adds a Proxy Profile's credential plaintext. The domain
// Config never serializes it.
type jsonProxyProfile struct {
	domainvault.ProxyProfile
	Password string `json:"password,omitempty"`
}

// jsonNetworkProfile mirrors the domain Network Profile and adds the
// credential plaintext a destructive export may write. The non-secret fields
// keep the domain JSON tags so an ordinary export is byte-compatible with the
// document existing importers already read.
type jsonNetworkProfile struct {
	ID        string                         `json:"id"`
	Label     string                         `json:"label"`
	Kind      domainvault.NetworkProfileKind `json:"kind"`
	Tailscale *jsonNetworkTailscale          `json:"tailscale,omitempty"`
	WireGuard *jsonNetworkWireGuard          `json:"wireguard,omitempty"`
	OrderKey  int64                          `json:"orderKey"`
	CreatedAt time.Time                      `json:"createdAt"`
	UpdatedAt time.Time                      `json:"updatedAt"`
}

type jsonNetworkTailscale struct {
	Hostname   string   `json:"hostname,omitempty"`
	ControlURL string   `json:"controlUrl,omitempty"`
	Ephemeral  bool     `json:"ephemeral,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	HasAuthKey bool     `json:"hasAuthKey,omitempty"`
	AuthKey    string   `json:"authKey,omitempty"`
}

type jsonNetworkWireGuard struct {
	Addresses     []string          `json:"addresses,omitempty"`
	DNS           []string          `json:"dns,omitempty"`
	MTU           int               `json:"mtu,omitempty"`
	ListenPort    int               `json:"listenPort,omitempty"`
	Peers         []jsonNetworkPeer `json:"peers,omitempty"`
	HasPrivateKey bool              `json:"hasPrivateKey,omitempty"`
	PrivateKey    string            `json:"privateKey,omitempty"`
}

type jsonNetworkPeer struct {
	ID                  string   `json:"id"`
	PublicKey           string   `json:"publicKey"`
	Endpoint            string   `json:"endpoint,omitempty"`
	AllowedIPs          []string `json:"allowedIps,omitempty"`
	PersistentKeepalive int      `json:"persistentKeepalive,omitempty"`
	HasPresharedKey     bool     `json:"hasPresharedKey,omitempty"`
	PresharedKey        string   `json:"presharedKey,omitempty"`
}

// jsonHost adds the fields the domain Host intentionally omits: credential
// plaintext and the marked CSV-shaped reference fields.
type jsonHost struct {
	domainvault.Host
	Password   string `json:"password,omitempty"`
	KeyPath    string `json:"keyPath,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
	Proxy      string `json:"proxy,omitempty"`
	// VNCPassword is present only in a destructive export. The embedded Host
	// carries the HasVNCPassword marker, and this value is a separate
	// credential from the SSH password above.
	VNCPassword string `json:"vncPassword,omitempty"`
	// TOTP carries the authenticator URI only in a destructive export. The
	// embedded Host still serializes its HasTOTP marker.
	TOTP string `json:"totp,omitempty"`
}

type jsonKey struct {
	domainvault.Key
	PrivateKey string `json:"privateKey,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

type jsonKnownHost struct {
	Hostname    string `json:"hostname"`
	Port        int    `json:"port"`
	KeyType     string `json:"keyType"`
	PublicKey   string `json:"publicKey,omitempty"`
	Fingerprint string `json:"fingerprint"`
	// IsCertificateAuthority marks a signing CA recorded as a trust anchor
	// rather than a presented key. It is omitted for an ordinary key, so the
	// common document stays byte-identical.
	IsCertificateAuthority bool      `json:"isCertificateAuthority,omitempty"`
	DiscoveredAt           time.Time `json:"discoveredAt"`
	LastSeen               time.Time `json:"lastSeen"`
	ConvertedToHostID      string    `json:"convertedToHostId,omitempty"`
}

type jsonSnippet struct {
	ID              string                              `json:"id,omitempty"`
	Label           string                              `json:"label"`
	Command         string                              `json:"command"`
	Tags            []string                            `json:"tags,omitempty"`
	Package         string                              `json:"package,omitempty"`
	Targets         []string                            `json:"targets,omitempty"`
	TargetGroups    []string                            `json:"targetGroups,omitempty"`
	TargetsAllHosts bool                                `json:"targetsAllHosts,omitempty"`
	NoAutoRun       bool                                `json:"noAutoRun,omitempty"`
	MultiLineMode   domainvault.SnippetMultiLineRunMode `json:"multiLineRunMode,omitempty"`
	VariableValues  map[string]string                   `json:"variableValues,omitempty"`
	// Script-kind fields ride the same Snippet record so an export restores
	// automation scripts beside text Snippets.
	Kind           domainvault.SnippetKind    `json:"kind,omitempty"`
	Language       domainvault.ScriptLanguage `json:"language,omitempty"`
	Description    string                     `json:"description,omitempty"`
	Trigger        domainvault.ScriptTrigger  `json:"trigger,omitempty"`
	TriggerPattern string                     `json:"triggerPattern,omitempty"`
}

func exportJSON(d Dataset, opts Options) ([]byte, error) {
	document := jsonDocument{
		Kind:            KindVault,
		Version:         Version,
		ExportedAt:      opts.exportedAt(),
		Groups:          sortedGroups(d.Groups),
		SnippetPackages: sortedStrings(snippetPackagePaths(d)),
		Notes:           sortedNotes(d.Notes),
		NoteGroups:      sortedStrings(noteGroupPaths(d)),
	}
	for _, identity := range sortedIdentities(d.Identities) {
		entry := jsonIdentity{Identity: identity}
		if opts.IncludeSecrets {
			entry.Password = d.IdentityPasswords[string(identity.ID)]
		}
		document.Identities = append(document.Identities, entry)
	}
	for _, profile := range sortedProxies(d.ProxyProfiles) {
		entry := jsonProxyProfile{ProxyProfile: profile}
		if opts.IncludeSecrets {
			entry.Password = d.ProxyProfilePasswords[profile.ID]
		}
		document.ProxyProfiles = append(document.ProxyProfiles, entry)
	}
	// An ordinary export carries only the non-secret configuration and the
	// Has* markers. A destructive export additionally writes the credentials
	// the caller loaded; the markers stay unchanged so a reader can tell
	// whether the source device had a stored credential.
	document.NetworkProfiles = networkProfileDocuments(d.NetworkProfiles, d.NetworkSecrets, opts.IncludeSecrets)
	keys := sortedKeys(d.Keys)
	keyByID := make(map[string]domainvault.Key, len(keys))
	document.Keys = make([]jsonKey, 0, len(keys))
	for _, key := range keys {
		keyByID[string(key.Key.ID)] = key.Key
		entry := jsonKey{Key: key.Key}
		if opts.IncludeSecrets {
			entry.PrivateKey = key.PrivateKey
			entry.Passphrase = key.Passphrase
		}
		document.Keys = append(document.Keys, entry)
	}
	document.DataProfiles = sortedDataProfiles(d.DataProfiles)
	document.KnownHosts = knownHostDocuments(d.KnownHosts)

	for _, host := range sortedHosts(d.Hosts) {
		entry := jsonHost{Host: host.Host}
		if opts.IncludeSecrets {
			entry.Password = host.Password
			entry.VNCPassword = host.VNCPassword
			entry.TOTP = host.TOTP
		}
		entry.KeyPath = vaultimport.EncodeMarkedField(host.KeyPath, vaultimport.MarkerKeyPath)
		if opts.IncludeSecrets {
			entry.Passphrase = vaultimport.EncodeMarkedField(host.Passphrase, vaultimport.MarkerPassphrase)
		}
		if proxy := host.Host.Proxy; proxy != nil {
			value := FormatProxy(*proxy, host.ProxyPassword, opts.IncludeSecrets)
			entry.Proxy = vaultimport.EncodeMarkedField(value, vaultimport.MarkerProxy)
		}
		document.Hosts = append(document.Hosts, entry)
	}
	document.Snippets = snippetDocuments(sortedSnippets(d.Snippets))

	return marshal(document)
}

// networkProfileDocuments renders the portable Network Profile family. Secret
// fields are copied only when includeSecrets is true; the Has* markers are
// always copied from the source record and describe its secret store, not the
// destination's.
func networkProfileDocuments(profiles []domainvault.NetworkProfile,
	secrets map[string]NetworkProfileSecrets, includeSecrets bool) []jsonNetworkProfile {

	sorted := sortedNetworkProfiles(profiles)
	out := make([]jsonNetworkProfile, 0, len(sorted))
	for _, profile := range sorted {
		entry := jsonNetworkProfile{
			ID:        profile.ID,
			Label:     profile.Label,
			Kind:      profile.Kind,
			OrderKey:  profile.OrderKey,
			CreatedAt: profile.CreatedAt,
			UpdatedAt: profile.UpdatedAt,
		}
		secret := secrets[profile.ID]
		if profile.Tailscale != nil {
			config := &jsonNetworkTailscale{
				Hostname:   profile.Tailscale.Hostname,
				ControlURL: profile.Tailscale.ControlURL,
				Ephemeral:  profile.Tailscale.Ephemeral,
				Tags:       append([]string(nil), profile.Tailscale.Tags...),
				HasAuthKey: profile.Tailscale.HasAuthKey,
			}
			if includeSecrets {
				config.AuthKey = secret.AuthKey
			}
			entry.Tailscale = config
		}
		if profile.WireGuard != nil {
			config := &jsonNetworkWireGuard{
				Addresses:     append([]string(nil), profile.WireGuard.Addresses...),
				DNS:           append([]string(nil), profile.WireGuard.DNS...),
				MTU:           profile.WireGuard.MTU,
				ListenPort:    profile.WireGuard.ListenPort,
				HasPrivateKey: profile.WireGuard.HasPrivateKey,
				Peers:         make([]jsonNetworkPeer, 0, len(profile.WireGuard.Peers)),
			}
			if includeSecrets {
				config.PrivateKey = secret.PrivateKey
			}
			for _, peer := range profile.WireGuard.Peers {
				document := jsonNetworkPeer{
					ID:                  peer.ID,
					PublicKey:           peer.PublicKey,
					Endpoint:            peer.Endpoint,
					AllowedIPs:          append([]string(nil), peer.AllowedIPs...),
					PersistentKeepalive: peer.PersistentKeepalive,
					HasPresharedKey:     peer.HasPresharedKey,
				}
				if includeSecrets {
					document.PresharedKey = secret.PresharedKeys[peer.ID]
				}
				config.Peers = append(config.Peers, document)
			}
			entry.WireGuard = config
		}
		out = append(out, entry)
	}
	return out
}

// sortedDataProfiles orders records by ID so the same Vault exports the same
// bytes. pluginData travels verbatim as part of each profile.
func sortedDataProfiles(profiles []domainplugin.DataProfile) []domainplugin.DataProfile {
	out := append([]domainplugin.DataProfile(nil), profiles...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func marshal(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// ---------------------------------------------------------------- CSV

// Header is the canonical Netcatty CSV header: the original fourteen columns
// in the exact order the ticket-24 importer expects, followed by VNC,
// VNCPassword, and Transport. An older reader ignores the appended columns and
// reads an SSH Host as plain SSH.
func Header() []string { return vaultimport.CSVHeader() }

// Column indexes of the Host CSV header. These cells carry raw passwords and
// already-marked references, so they skip the formula guard; every other cell
// is guarded. VNC, VNCPassword, and Transport are appended after the original
// fourteen columns; VNCPassword is a raw credential and is never guarded.
const (
	csvPasswordColumn    = 8
	csvLocalShellColumn  = 13
	csvVNCPasswordColumn = 15
)

func exportCSV(d Dataset, opts Options) ([]byte, []Issue, error) {
	var out strings.Builder
	var issues []Issue
	// The original Electron exporter wrote a UTF-8 BOM so spreadsheet tools
	// read non-ASCII labels correctly. The importer strips it in Detect.
	out.WriteString("\xef\xbb\xbf")
	out.WriteString(strings.Join(Header(), ","))
	out.WriteString("\r\n")
	// A jump chain is written as Host references, so the whole Host set must be
	// known before the first row is serialized.
	hostsByID := make(map[string]domainvault.Host, len(d.Hosts))
	for _, host := range d.Hosts {
		hostsByID[string(host.Host.ID)] = host.Host
	}
	for _, host := range sortedHosts(d.Hosts) {
		password, passphrase := "", ""
		if opts.IncludeSecrets {
			password, passphrase = host.Password, host.Passphrase
		}
		if host.Host.Protocol == domainvault.ProtocolVNC {
			// A VNC Host never uses the SSH password slot, even when a legacy
			// record still advertises it. Its credential lives only in
			// VNCPassword.
			password = ""
		}
		proxy := ""
		if host.Host.Proxy != nil {
			proxy = vaultimport.EncodeMarkedField(
				FormatProxy(*host.Host.Proxy, host.ProxyPassword, opts.IncludeSecrets),
				vaultimport.MarkerProxy)
		}
		jumpValue, jumpCode, hop := formatCSVProxyJump(host.Host, hostsByID)
		proxyJump := vaultimport.EncodeMarkedField(jumpValue, vaultimport.MarkerProxyJump)
		if jumpCode != "" {
			issues = append(issues, Issue{
				Host: exportHostName(host.Host), Code: jumpCode, Hop: hop,
			})
		}
		vnc := vaultimport.EncodeVNCConfig(csvVNCConfig(host.Host.VNC))
		vncPassword := ""
		if opts.IncludeSecrets {
			vncPassword = host.VNCPassword
		}
		row := []string{
			host.Host.Group,
			host.Host.Label,
			strings.Join(host.Host.Tags, ","),
			host.Host.Notes,
			formatHostname(host.Host.Hostname),
			string(host.Host.Protocol),
			portText(host.Host),
			host.Host.Username,
			password,
			vaultimport.EncodeMarkedField(host.KeyPath, vaultimport.MarkerKeyPath),
			vaultimport.EncodeMarkedField(passphrase, vaultimport.MarkerPassphrase),
			proxy,
			proxyJump,
			"",
			vnc,
			vncPassword,
			// The raw stored value, not the presentation label: an unknown or
			// unsupported transport must survive export so re-import rejects
			// it instead of silently turning into plain SSH.
			string(host.Host.Transport),
		}
		for index, value := range row {
			if index > 0 {
				out.WriteByte(',')
			}
			// Passwords and marked reference fields stay byte-exact; every
			// other cell gets the spreadsheet formula guard. The VNC
			// configuration marker starts with an underscore, so guarding it
			// never rewrites the value, and the VNC password is a credential
			// that must stay byte-exact.
			guard := index < csvPasswordColumn ||
				(index > csvLocalShellColumn && index != csvVNCPasswordColumn)
			out.WriteString(vaultimport.EscapeCSVField(value, guard))
		}
		out.WriteString("\r\n")
	}
	return []byte(out.String()), issues, nil
}

// csvVNCConfig maps the domain viewer configuration onto the portable import
// type. A nil configuration writes an empty VNC cell, not a zero-value one.
func csvVNCConfig(config *domainvault.VNCConfig) *vaultimport.VNCConfig {
	if config == nil {
		return nil
	}
	return &vaultimport.VNCConfig{
		DisplayMode:                  string(config.DisplayMode),
		FitMode:                      string(config.FitMode),
		ViewOnly:                     config.ViewOnly,
		Shared:                       config.Shared,
		CursorMode:                   string(config.CursorMode),
		PlaintextWarningAcknowledged: config.PlaintextWarningAcknowledged,
		WebSocket:                    config.WebSocket,
		WebSocketPath:                config.WebSocketPath,
		WebSocketSecure:              config.WebSocketSecure,
	}
}

// exportHostName names one exported Host in a warning, falling back to the
// stable ID when the label is empty.
func exportHostName(host domainvault.Host) string {
	if label := strings.TrimSpace(host.Label); label != "" {
		return label
	}
	return string(host.ID)
}

// FormatProxy renders a proxy in the CSV proxy representation. The password
// is included only when includeSecrets is true.
func FormatProxy(proxy domainvault.ProxyConfig, password string, includeSecrets bool) string {
	if proxy.Type == domainvault.ProxyCommand {
		return "command://" + proxy.Command
	}
	scheme := "http"
	if proxy.Type == domainvault.ProxySOCKS5 {
		scheme = "socks5"
	}
	username := strings.TrimSpace(proxy.Username)
	auth := ""
	if username != "" {
		auth = vaultimport.EscapeComponent(username)
		if includeSecrets && password != "" {
			auth += ":" + vaultimport.EscapeComponent(password)
		}
		auth += "@"
	}
	host := strings.TrimSpace(proxy.Host)
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return scheme + "://" + auth + host + ":" + strconv.Itoa(proxy.Port)
}

// formatCSVProxyJump renders a Host's jump chain as an OpenSSH ProxyJump
// value: [user@]host[:port] hops, comma separated, first hop closest to the
// client. An empty cell means no chain. A chain is omitted entirely when a hop
// is missing from the export or cannot be represented, so a shortened list is
// never written back as if it were the whole chain. An omitted chain also
// returns the reason and the offending hop so the caller can warn.
func formatCSVProxyJump(host domainvault.Host, hostsByID map[string]domainvault.Host) (string, IssueCode, string) {
	if host.HostChain == nil || len(host.HostChain.HostIDs) == 0 {
		return "", "", ""
	}
	hops := make([]string, 0, len(host.HostChain.HostIDs))
	for _, id := range host.HostChain.HostIDs {
		hop, found := hostsByID[string(id)]
		if !found {
			return "", IssueJumpHopMissing, string(id)
		}
		formatted, ok := formatCSVProxyJumpHop(hop)
		if !ok {
			return "", IssueJumpHopUnrepresentable, exportHostName(hop)
		}
		hops = append(hops, formatted)
	}
	return strings.Join(hops, ","), "", ""
}

// formatCSVProxyJumpHop writes one hop. Port 22 is omitted, IPv6 addresses are
// bracketed, and a value that would break the comma-separated cell is refused.
func formatCSVProxyJumpHop(host domainvault.Host) (string, bool) {
	if !canServeAsSSHJump(host.Protocol) {
		return "", false
	}
	username := strings.TrimSpace(host.Username)
	hostname := strings.TrimSpace(host.Hostname)
	if len(hostname) >= 2 && strings.HasPrefix(hostname, "[") &&
		strings.HasSuffix(hostname, "]") {
		hostname = hostname[1 : len(hostname)-1]
	}
	if hostname == "" || unsafeCSVJumpField(username) || unsafeCSVJumpField(hostname) {
		return "", false
	}
	port := host.Port
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		return "", false
	}
	hostPart := hostname
	if strings.Contains(hostname, ":") {
		hostPart = "[" + hostname + "]"
	}
	hop := hostPart
	if username != "" {
		hop = username + "@" + hostPart
	}
	if port != 22 {
		hop += ":" + strconv.Itoa(port)
	}
	return hop, true
}

// canServeAsSSHJump reports whether a Host's protocol can be dialed as a jump
// hop. Only SSH does: a Mosh or ET Host is still an SSH Host at that layer, so
// its protocol value is ssh, while Telnet and VNC cannot carry a chained
// session.
func canServeAsSSHJump(protocol domainvault.Protocol) bool {
	switch protocol {
	case "", domainvault.ProtocolSSH:
		return true
	default:
		return false
	}
}

// unsafeCSVJumpField reports a value that would be split by the hop separators
// or would change the ProxyJump grammar.
func unsafeCSVJumpField(value string) bool {
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) ||
			r == ',' || r == '#' || r == '@' {
			return true
		}
	}
	return false
}

// formatHostname brackets a bare IPv6 address so the port separator stays
// unambiguous.
func formatHostname(hostname string) string {
	if strings.Contains(hostname, ":") && !strings.HasPrefix(hostname, "[") {
		return "[" + hostname + "]"
	}
	return hostname
}

// portText writes the endpoint an imported Host would use. A zero port means
// the protocol default (22 SSH and its transports, 23 Telnet, 5900 VNC) is the
// value that survives a round trip.
func portText(host domainvault.Host) string {
	return strconv.Itoa(domainvault.EffectivePort(host.Protocol, host.Port))
}

// ---------------------------------------------------------------- Snippets

type snippetsDocument struct {
	Kind            string        `json:"kind"`
	Version         int           `json:"version"`
	ExportedAt      string        `json:"exportedAt"`
	SnippetPackages []string      `json:"snippetPackages"`
	Snippets        []jsonSnippet `json:"snippets"`
}

func exportSnippets(d Dataset, opts Options) ([]byte, error) {
	return marshal(snippetsDocument{
		Kind:            KindSnippets,
		Version:         Version,
		ExportedAt:      opts.exportedAt(),
		SnippetPackages: sortedStrings(snippetPackagePaths(d)),
		Snippets:        snippetDocuments(sortedSnippets(d.Snippets)),
	})
}

// snippetDocuments keeps explicit Host targets as references. They may be
// dangling in the destination Vault, but dropping them loses the Snippet's
// configured scope; group scope and the all-hosts scope survive as before.
func snippetDocuments(snippets []domainvault.Snippet) []jsonSnippet {
	out := make([]jsonSnippet, 0, len(snippets))
	for _, snippet := range snippets {
		entry := jsonSnippet{
			ID:             snippet.ID,
			Label:          snippet.Label,
			Command:        snippet.Command,
			Tags:           append([]string(nil), snippet.Tags...),
			Package:        snippet.Package,
			NoAutoRun:      snippet.NoAutoRun,
			MultiLineMode:  snippet.MultiLineRunMode,
			VariableValues: cloneStringMap(snippet.VariableValues),
			Kind:           snippet.Kind,
			Language:       snippet.Language,
			Description:    snippet.Description,
			Trigger:        snippet.Trigger,
			TriggerPattern: snippet.TriggerPattern,
		}
		if snippet.TargetsAllHosts {
			entry.TargetsAllHosts = true
		} else {
			entry.TargetGroups = append([]string(nil), snippet.TargetGroups...)
			for _, target := range snippet.Targets {
				entry.Targets = append(entry.Targets, string(target))
			}
		}
		out = append(out, entry)
	}
	return out
}

func cloneStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]string, len(values))
	for name, value := range values {
		out[name] = value
	}
	return out
}

func snippetPackagePaths(d Dataset) []string {
	paths := make([]string, 0, len(d.SnippetPackages))
	for _, pkg := range d.SnippetPackages {
		paths = append(paths, pkg.Path)
	}
	for _, snippet := range d.Snippets {
		path := snippet.Package
		for path != "" {
			paths = append(paths, path)
			if index := strings.LastIndexByte(path, '/'); index >= 0 {
				path = path[:index]
				continue
			}
			path = ""
		}
	}
	return paths
}

// ---------------------------------------------------------------- Notes

func exportNotesMarkdown(d Dataset) []byte {
	var out strings.Builder
	for index, note := range sortedNotes(d.Notes) {
		if index > 0 {
			out.WriteString("\n\n---\n\n")
		}
		if group := domainvault.NormalizeGroup(note.Group); group != "" {
			fmt.Fprintf(&out, "<!-- group: %s -->\n\n", group)
		}
		fmt.Fprintf(&out, "# %s\n\n", note.Title)
		out.WriteString(note.Content)
	}
	return []byte(out.String())
}

func exportNotesHTML(d Dataset, opts Options) []byte {
	notes := sortedNotes(d.Notes)
	var source strings.Builder
	for index, note := range notes {
		if index > 0 {
			source.WriteString("\n\n---\n\n")
		}
		fmt.Fprintf(&source, "# %s\n\n%s", note.Title, note.Content)
	}
	title := opts.Title
	if title == "" {
		title = "Vault Notes"
	}
	return []byte(markdown.HTMLPage(title, source.String()))
}

func exportNotesZIP(d Dataset) ([]byte, error) {
	return NotesArchive(d.Notes, d.NoteGroups)
}

// NotesArchive writes one Markdown entry per Note plus a versioned manifest.
// The directory layout stays human-readable; the manifest records the exact
// Note Group, title, and identity, so duplicate titles and titles containing
// path separators round-trip without ambiguity. The manifest entry name is
// reserved before Note names are assigned so a Note cannot shadow it.
func NotesArchive(notes []domainvault.Note, noteGroups []domainvault.NoteGroup) ([]byte, error) {
	sorted := sortedNotes(notes)
	groupSet := make(map[string]bool)
	for _, group := range noteGroups {
		for _, groupPath := range domainvault.GroupAncestors(group.Path) {
			groupSet[groupPath] = true
		}
	}
	for _, note := range sorted {
		for _, groupPath := range domainvault.GroupAncestors(note.Group) {
			groupSet[groupPath] = true
		}
	}
	groups := make([]string, 0, len(groupSet))
	for groupPath := range groupSet {
		groups = append(groups, groupPath)
	}
	sort.Strings(groups)
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	used := map[string]int{strings.ToLower(vaultimport.NotesManifestName): 1}
	taken := map[string]bool{strings.ToLower(vaultimport.NotesManifestName): true}
	entries := make([]vaultimport.NotesManifestEntry, 0, len(sorted))
	for _, note := range sorted {
		base := noteArchiveName(note)
		key := strings.ToLower(base)
		used[key]++
		name := base
		if used[key] > 1 {
			name = addNameSuffix(base, used[key])
		}
		// A suffixed name can itself collide with a real title ("A" and
		// "A-2"), and duplicate entry names would make the manifest path
		// ambiguous. Keep counting until the path is actually free.
		for taken[strings.ToLower(name)] {
			used[key]++
			name = addNameSuffix(base, used[key])
		}
		taken[strings.ToLower(name)] = true
		if err := writeZipEntry(archive, name, note.Content); err != nil {
			_ = archive.Close()
			return nil, err
		}
		entries = append(entries, vaultimport.NotesManifestEntry{
			Path: name, Title: note.Title,
			Group: domainvault.NormalizeGroup(note.Group), ID: note.ID,
		})
	}
	manifest, err := marshal(vaultimport.NotesManifest{
		Kind: vaultimport.KindNotes, Version: Version, Entries: entries,
		NoteGroups: groups,
	})
	if err != nil {
		_ = archive.Close()
		return nil, err
	}
	if err := writeZipEntry(archive, vaultimport.NotesManifestName, string(manifest)); err != nil {
		_ = archive.Close()
		return nil, err
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeZipEntry(archive *zip.Writer, name, content string) error {
	writer, err := archive.Create(name)
	if err != nil {
		return err
	}
	_, err = writer.Write([]byte(content))
	return err
}

func noteArchiveName(note domainvault.Note) string {
	segments := make([]string, 0, 4)
	for _, segment := range strings.Split(domainvault.NormalizeGroup(note.Group), "/") {
		if segment == "" {
			continue
		}
		segments = append(segments, SanitizeName(segment, "group"))
	}
	segments = append(segments, SanitizeName(note.Title, "note")+".md")
	return strings.Join(segments, "/")
}

func addNameSuffix(name string, count int) string {
	dot := strings.LastIndexByte(name, '.')
	suffix := "-" + strconv.Itoa(count)
	if dot < 0 {
		return name + suffix
	}
	return name[:dot] + suffix + name[dot:]
}

// ---------------------------------------------------------------- Keys

type keysDocument struct {
	Kind           string    `json:"kind"`
	Version        int       `json:"version"`
	ExportedAt     string    `json:"exportedAt"`
	AuthorizedKeys string    `json:"authorizedKeys"`
	Keys           []jsonKey `json:"keys"`
}

func exportKeys(d Dataset, opts Options) ([]byte, error) {
	keys := sortedKeys(d.Keys)
	document := keysDocument{
		Kind:       KindKeys,
		Version:    Version,
		ExportedAt: opts.exportedAt(),
		Keys:       make([]jsonKey, 0, len(keys)),
	}
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		entry := jsonKey{Key: key.Key}
		if opts.IncludeSecrets {
			entry.PrivateKey = key.PrivateKey
			entry.Passphrase = key.Passphrase
		}
		document.Keys = append(document.Keys, entry)
		if line := authorizedKeysLine(key.Key); line != "" {
			lines = append(lines, line)
		}
	}
	document.AuthorizedKeys = strings.Join(lines, "\n")
	if len(lines) > 0 {
		document.AuthorizedKeys += "\n"
	}
	return marshal(document)
}

// authorizedKeysLine renders one public key in authorized_keys form. The label
// is the comment, so the line is still attributable when pasted into a server.
func authorizedKeysLine(key domainvault.Key) string {
	publicKey := strings.TrimSpace(key.PublicKey)
	if publicKey == "" {
		return ""
	}
	label := strings.ReplaceAll(strings.TrimSpace(key.Label), "\n", " ")
	if label == "" {
		return publicKey
	}
	return publicKey + " " + label
}

// ---------------------------------------------------------------- Themes

type themesDocument struct {
	Kind        string   `json:"kind"`
	Version     int      `json:"version"`
	ExportedAt  string   `json:"exportedAt"`
	ActiveTheme string   `json:"activeTheme"`
	Themes      []string `json:"themes"`
}

func exportThemes(d Dataset, opts Options) ([]byte, error) {
	active := strings.TrimSpace(d.ActiveTheme)
	if active == "" {
		active = "dark"
	}
	return marshal(themesDocument{
		Kind:        KindThemes,
		Version:     Version,
		ExportedAt:  opts.exportedAt(),
		ActiveTheme: active,
		Themes:      []string{"light", "dark"},
	})
}

// ---------------------------------------------------------------- Logs

type logsDocument struct {
	Kind           string                        `json:"kind"`
	Version        int                           `json:"version"`
	ExportedAt     string                        `json:"exportedAt"`
	ConnectionLogs []domainhistory.ConnectionLog `json:"connectionLogs"`
}

func exportLogsJSON(d Dataset, opts Options) ([]byte, error) {
	return marshal(logsDocument{
		Kind:           KindLogs,
		Version:        Version,
		ExportedAt:     opts.exportedAt(),
		ConnectionLogs: sortedLogs(d.Logs),
	})
}

// LogsHeader is the connection-log CSV header.
var logsHeader = []string{
	"Kind", "Status", "Host", "Address", "User", "Session",
	"StartedAt", "EndedAt", "Command", "Error",
}

func exportLogsCSV(d Dataset) []byte {
	var out strings.Builder
	// Match the Hosts CSV: the original exporter wrote a UTF-8 BOM.
	out.WriteString("\xef\xbb\xbf")
	out.WriteString(strings.Join(logsHeader, ","))
	out.WriteString("\r\n")
	for _, log := range sortedLogs(d.Logs) {
		row := []string{
			"connection", string(log.Status), log.HostLabel, log.Hostname,
			log.Username, string(log.SessionID), log.StartedAt.UTC().Format(time.RFC3339),
			formatOptionalTime(log.EndedAt), log.Kind, log.Error,
		}
		writeCSVRow(&out, row)
	}
	return []byte(out.String())
}

func writeCSVRow(out *strings.Builder, row []string) {
	for index, value := range row {
		if index > 0 {
			out.WriteByte(',')
		}
		out.WriteString(vaultimport.EscapeCSVField(value, true))
	}
	out.WriteString("\r\n")
}

func formatOptionalTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

// ---------------------------------------------------------------- ordering

// sortedByOrder returns a copy ordered by the stored order key and then the
// identity tie-breaker, which keeps every export deterministic.
func sortedByOrder[T any](items []T, order func(T) int64, id func(T) string) []T {
	out := append([]T(nil), items...)
	sort.SliceStable(out, func(i, j int) bool {
		return lessRecord(order(out[i]), id(out[i]), order(out[j]), id(out[j]))
	})
	return out
}

func sortedHosts(hosts []Host) []Host {
	return sortedByOrder(hosts, func(h Host) int64 { return h.Host.OrderKey },
		func(h Host) string { return string(h.Host.ID) })
}

func sortedKeys(keys []Key) []Key {
	return sortedByOrder(keys, func(k Key) int64 { return k.Key.OrderKey },
		func(k Key) string { return string(k.Key.ID) })
}

func sortedGroups(groups []domainvault.Group) []domainvault.Group {
	return sortedByOrder(groups, func(g domainvault.Group) int64 { return g.OrderKey },
		func(g domainvault.Group) string { return g.Path })
}

func sortedIdentities(items []domainvault.Identity) []domainvault.Identity {
	return sortedByOrder(items, func(v domainvault.Identity) int64 { return v.OrderKey },
		func(v domainvault.Identity) string { return string(v.ID) })
}

func sortedProxies(items []domainvault.ProxyProfile) []domainvault.ProxyProfile {
	return sortedByOrder(items, func(p domainvault.ProxyProfile) int64 { return p.OrderKey },
		func(p domainvault.ProxyProfile) string { return p.ID })
}

func sortedNetworkProfiles(items []domainvault.NetworkProfile) []domainvault.NetworkProfile {
	return sortedByOrder(items, func(p domainvault.NetworkProfile) int64 { return p.OrderKey },
		func(p domainvault.NetworkProfile) string { return p.ID })
}

func sortedSnippets(items []domainvault.Snippet) []domainvault.Snippet {
	return sortedByOrder(items, func(s domainvault.Snippet) int64 { return s.OrderKey },
		func(s domainvault.Snippet) string { return s.ID })
}

func sortedNotes(items []domainvault.Note) []domainvault.Note {
	return sortedByOrder(items, func(n domainvault.Note) int64 { return n.OrderKey },
		func(n domainvault.Note) string { return n.ID })
}

func sortedLogs(items []domainhistory.ConnectionLog) []domainhistory.ConnectionLog {
	out := append([]domainhistory.ConnectionLog(nil), items...)
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func lessRecord(leftOrder int64, leftID string, rightOrder int64, rightID string) bool {
	if leftOrder != rightOrder {
		return leftOrder < rightOrder
	}
	return leftID < rightID
}

func sortedStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func noteGroupPaths(d Dataset) []string {
	paths := make([]string, 0, len(d.NoteGroups))
	for _, group := range d.NoteGroups {
		paths = append(paths, group.Path)
	}
	return paths
}

func knownHostDocuments(items []domainconn.KnownHost) []jsonKnownHost {
	out := make([]jsonKnownHost, 0, len(items))
	sorted := append([]domainconn.KnownHost(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Hostname != sorted[j].Hostname {
			return sorted[i].Hostname < sorted[j].Hostname
		}
		if sorted[i].Port != sorted[j].Port {
			return sorted[i].Port < sorted[j].Port
		}
		return sorted[i].KeyType < sorted[j].KeyType
	})
	for _, host := range sorted {
		out = append(out, jsonKnownHost{
			Hostname:               host.Hostname,
			Port:                   host.Port,
			KeyType:                host.KeyType,
			PublicKey:              host.PublicKey,
			Fingerprint:            host.Fingerprint,
			IsCertificateAuthority: host.IsCertificateAuthority,
			DiscoveredAt:           host.DiscoveredAt,
			LastSeen:               host.LastSeen,
			ConvertedToHostID:      host.ConvertedToHostID,
		})
	}
	return out
}
