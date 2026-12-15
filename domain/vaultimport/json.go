package vaultimport

import (
	"encoding/json"
	"strings"
	"time"
)

// jsonDocument is the versioned Netcatty JSON envelope. The exporter writes
// KindNetcattyVault and every format version 1; imports accept the same.
type jsonDocument struct {
	Kind            string               `json:"kind"`
	Version         int                  `json:"version"`
	Groups          []jsonGroup          `json:"groups"`
	Hosts           []jsonHost           `json:"hosts"`
	Keys            []jsonKey            `json:"keys"`
	Identities      []jsonIdentity       `json:"identities"`
	ProxyProfiles   []jsonProxyProfile   `json:"proxyProfiles"`
	NetworkProfiles []jsonNetworkProfile `json:"networkProfiles"`
	KnownHosts      []jsonKnownHost      `json:"knownHosts"`
	Snippets        []jsonSnippet        `json:"snippets"`
	SnippetPackages []string             `json:"snippetPackages"`
	// Notes and NoteGroups are read raw only to reject legacy Note families.
	// The host Notes path is gone, so a non-empty value fails the import while
	// an empty one is stripped.
	Notes      json.RawMessage `json:"notes"`
	NoteGroups json.RawMessage `json:"noteGroups"`
}

type jsonGroup struct {
	Path string `json:"path"`
}

type jsonHost struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Hostname string `json:"hostname"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Protocol string `json:"protocol"`
	// Transport selects an SSH Host's Session transport. An absent value is
	// plain SSH.
	Transport string   `json:"transport"`
	Group     string   `json:"group"`
	Tags      []string `json:"tags"`
	Notes     string   `json:"notes"`
	Pinned    bool     `json:"pinned"`
	// KeyPath, Passphrase, and Proxy are marked fields, exactly as in CSV.
	KeyPath    string `json:"keyPath"`
	Passphrase string `json:"passphrase"`
	Proxy      string `json:"proxy"`
	Password   string `json:"password"`
	// VNC is a VNC Host's viewer configuration. It is nil on every other
	// protocol. VNCPassword is credential plaintext present only in a
	// destructive export, and it is a separate slot from Password.
	VNC         *jsonVNCConfig `json:"vnc"`
	VNCPassword string         `json:"vncPassword"`
	// TOTP is the Host authenticator URI. It is present only in a destructive
	// export.
	TOTP  string `json:"totp"`
	KeyID string `json:"keyId"`
	// IdentityID, AuthMethod, UseSSHAgent, RequiresMFA, and the advanced
	// options round-trip the Host's authentication and negotiation policy.
	IdentityID             string          `json:"identityId"`
	AuthMethod             string          `json:"authMethod"`
	UseSSHAgent            bool            `json:"useSshAgent"`
	RequiresMFA            bool            `json:"requiresMfa"`
	X11Forwarding          bool            `json:"x11Forwarding"`
	X11WarningAcknowledged bool            `json:"x11WarningAcknowledged"`
	ProxyProfileID         string          `json:"proxyProfileId"`
	DirectProxy            bool            `json:"directProxy"`
	NetworkProfileID       string          `json:"networkProfileId"`
	StartupCommand         string          `json:"startupCommand"`
	LegacyAlgorithms       bool            `json:"legacyAlgorithms"`
	SkipEcdsaHostKey       bool            `json:"skipEcdsaHostKey"`
	Algorithms             *jsonAlgorithms `json:"algorithms"`
	DeviceType             string          `json:"deviceType"`
	Distro                 string          `json:"distro"`
	DistroMode             string          `json:"distroMode"`
	ManualDistro           string          `json:"manualDistro"`
	IconMode               string          `json:"iconMode"`
	IconID                 string          `json:"iconId"`
	IconColorMode          string          `json:"iconColorMode"`
	IconColor              string          `json:"iconColor"`
	IconColorCustom        string          `json:"iconColorCustom"`
	HostChain              *struct {
		HostIDs []string `json:"hostIds"`
	} `json:"hostChain"`
	// PluginData is retained as raw JSON so this package never interprets a
	// provider's fields. The application validates the structural subset.
	PluginData json.RawMessage `json:"pluginData"`
}

type jsonAlgorithms struct {
	KeyExchanges []string `json:"kex"`
	Ciphers      []string `json:"cipher"`
	MACs         []string `json:"hmac"`
	HostKeys     []string `json:"serverHostKey"`
}

// jsonVNCConfig is a VNC Host's viewer configuration. It mirrors the domain
// record's JSON names without importing it, so this package stays pure. Shared
// is a pointer so an absent key can default to true instead of reading as an
// explicit false.
type jsonVNCConfig struct {
	DisplayMode                  string `json:"displayMode"`
	FitMode                      string `json:"fitMode"`
	ViewOnly                     bool   `json:"viewOnly"`
	Shared                       *bool  `json:"shared"`
	CursorMode                   string `json:"cursorMode"`
	PlaintextWarningAcknowledged bool   `json:"plaintextWarningAcknowledged"`
	WebSocket                    bool   `json:"webSocket"`
	WebSocketPath                string `json:"webSocketPath"`
	WebSocketSecure              bool   `json:"webSocketSecure"`
}

type jsonKey struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Type        string `json:"type"`
	PublicKey   string `json:"publicKey"`
	Certificate string `json:"certificate"`
	Source      string `json:"source"`
	FilePath    string `json:"filePath"`
	PrivateKey  string `json:"privateKey"`
	Passphrase  string `json:"passphrase"`
}

type jsonIdentity struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Username    string `json:"username"`
	AuthMethod  string `json:"authMethod"`
	KeyID       string `json:"keyId"`
	HasPassword bool   `json:"hasPassword"`
	Password    string `json:"password"`
}

type jsonProxyProfile struct {
	ID       string    `json:"id"`
	Label    string    `json:"label"`
	Config   jsonProxy `json:"config"`
	Password string    `json:"password"`
}

type jsonProxy struct {
	Type        string `json:"type"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Command     string `json:"command"`
	Username    string `json:"username"`
	HasPassword bool   `json:"hasPassword"`
}

type jsonNetworkProfile struct {
	ID        string                `json:"id"`
	Label     string                `json:"label"`
	Kind      string                `json:"kind"`
	Tailscale *jsonTailscaleNetwork `json:"tailscale"`
	WireGuard *jsonWireGuardNetwork `json:"wireguard"`
}

type jsonTailscaleNetwork struct {
	Hostname   string   `json:"hostname"`
	ControlURL string   `json:"controlUrl"`
	Ephemeral  bool     `json:"ephemeral"`
	Tags       []string `json:"tags"`
	HasAuthKey bool     `json:"hasAuthKey"`
	// AuthKey is present only in a destructive export.
	AuthKey string `json:"authKey"`
}

type jsonWireGuardNetwork struct {
	Addresses     []string            `json:"addresses"`
	DNS           []string            `json:"dns"`
	MTU           int                 `json:"mtu"`
	ListenPort    int                 `json:"listenPort"`
	Peers         []jsonWireGuardPeer `json:"peers"`
	HasPrivateKey bool                `json:"hasPrivateKey"`
	// PrivateKey is present only in a destructive export.
	PrivateKey string `json:"privateKey"`
}

type jsonWireGuardPeer struct {
	ID                  string   `json:"id"`
	PublicKey           string   `json:"publicKey"`
	Endpoint            string   `json:"endpoint"`
	AllowedIPs          []string `json:"allowedIps"`
	PersistentKeepalive int      `json:"persistentKeepalive"`
	HasPresharedKey     bool     `json:"hasPresharedKey"`
	// PresharedKey is present only in a destructive export.
	PresharedKey string `json:"presharedKey"`
}

type jsonKnownHost struct {
	Hostname    string `json:"hostname"`
	Port        int    `json:"port"`
	KeyType     string `json:"keyType"`
	PublicKey   string `json:"publicKey"`
	Fingerprint string `json:"fingerprint"`
	// IsCertificateAuthority distinguishes a signing CA trust anchor from a
	// presented key so the Known Hosts view keeps that rendering after import.
	IsCertificateAuthority bool      `json:"isCertificateAuthority,omitempty"`
	DiscoveredAt           time.Time `json:"discoveredAt"`
	LastSeen               time.Time `json:"lastSeen"`
	ConvertedToHostID      string    `json:"convertedToHostId"`
}

type jsonSnippet struct {
	ID              string            `json:"id"`
	Label           string            `json:"label"`
	Command         string            `json:"command"`
	Tags            []string          `json:"tags"`
	Package         string            `json:"package"`
	Targets         []string          `json:"targets"`
	TargetGroups    []string          `json:"targetGroups"`
	TargetsAllHosts bool              `json:"targetsAllHosts"`
	NoAutoRun       bool              `json:"noAutoRun"`
	MultiLineMode   string            `json:"multiLineRunMode"`
	VariableValues  map[string]string `json:"variableValues"`
	Kind            string            `json:"kind"`
	Language        string            `json:"language"`
	Description     string            `json:"description"`
	Trigger         string            `json:"trigger"`
	TriggerPattern  string            `json:"triggerPattern"`
}

// parseJSON reads a Netcatty JSON document. Hosts without a usable hostname
// are reported by row and skipped; an unknown protocol never becomes SSH. The
// non-Host families are parsed in full so a round trip restores them too.
func parseJSON(text string) Result {
	result := Result{Format: FormatNetcattyJSON}
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	var document jsonDocument
	if err := json.Unmarshal([]byte(text), &document); err != nil {
		result.Issues = append(result.Issues, errorIssue(IssueInvalidJSON, 0, err.Error()))
		return result
	}
	if document.Kind != "" && document.Kind != KindNetcattyVault {
		result.Issues = append(result.Issues, errorIssue(IssueUnsupportedEntry, 0, document.Kind))
		return result
	}
	if document.Version != 0 && document.Version != 1 {
		result.Issues = append(result.Issues, errorIssue(IssueUnsupportedEntry, 0, "version"))
		return result
	}
	if hasLegacyNoteEntries(document.Notes) || hasLegacyNoteEntries(document.NoteGroups) {
		result.Issues = append(result.Issues, errorIssue(IssueLegacyNotes, 0, ""))
		return result
	}

	result.Family = familyFromJSON(document)

	keys := make(map[string]jsonKey, len(document.Keys))
	for _, key := range document.Keys {
		if key.ID != "" {
			keys[key.ID] = key
		}
	}
	// JumpRefs index Result.Records, not document.Hosts, so skipped invalid
	// hosts must not shift them.
	recordIndexByID := make(map[string]int, len(document.Hosts))
	var pendingChains [][]string

	for index, source := range document.Hosts {
		row := index + 1
		hostname := strings.TrimSpace(source.Hostname)
		if hostname == "" || !validHostname(hostname) {
			result.Issues = append(result.Issues,
				issue(IssueInvalidHostname, row, "hostname", hostname))
			continue
		}
		protocol := normalizeProtocol(source.Protocol)
		if source.Protocol != "" && protocol == "" {
			result.Issues = append(result.Issues,
				issue(IssueUnsupportedProtocol, row, "protocol", source.Protocol))
			continue
		}
		if protocol == "" {
			protocol = "ssh"
		}
		transport := ""
		if source.Transport != "" {
			value, ok := normalizeTransport(source.Transport)
			if !ok {
				result.Issues = append(result.Issues,
					issue(IssueUnsupportedProtocol, row, "transport", source.Transport))
				continue
			}
			// A transport belongs to an SSH Host. Another protocol clears it,
			// matching CSV and the domain normalizer, instead of saving a
			// setting its Session never reads.
			if protocol == "ssh" {
				transport = value
			}
		}
		record := Record{
			Row:                    row,
			Source:                 "json",
			SourceID:               source.ID,
			Label:                  strings.TrimSpace(source.Label),
			Hostname:               hostname,
			Username:               strings.TrimSpace(source.Username),
			Port:                   source.Port,
			Protocol:               protocol,
			Transport:              transport,
			Group:                  normalizeGroup(source.Group),
			Tags:                   append([]string(nil), source.Tags...),
			Notes:                  source.Notes,
			Password:               source.Password,
			VNC:                    vncConfigFromJSON(source.VNC),
			VNCPassword:            source.VNCPassword,
			TOTP:                   source.TOTP,
			Pinned:                 source.Pinned,
			IdentityID:             strings.TrimSpace(source.IdentityID),
			KeyID:                  strings.TrimSpace(source.KeyID),
			AuthMethod:             strings.TrimSpace(source.AuthMethod),
			UseSSHAgent:            source.UseSSHAgent,
			RequiresMFA:            source.RequiresMFA,
			X11Forwarding:          source.X11Forwarding,
			X11WarningAcknowledged: source.X11WarningAcknowledged,
			ProxyProfileID:         strings.TrimSpace(source.ProxyProfileID),
			DirectProxy:            source.DirectProxy,
			NetworkProfileID:       strings.TrimSpace(source.NetworkProfileID),
			StartupCommand:         source.StartupCommand,
			LegacyAlgorithms:       source.LegacyAlgorithms,
			SkipEcdsaHostKey:       source.SkipEcdsaHostKey,
			DeviceType:             strings.TrimSpace(source.DeviceType),
			Distro:                 strings.TrimSpace(source.Distro),
			DistroMode:             strings.TrimSpace(source.DistroMode),
			ManualDistro:           strings.TrimSpace(source.ManualDistro),
			IconMode:               strings.TrimSpace(source.IconMode),
			IconID:                 strings.TrimSpace(source.IconID),
			IconColorMode:          strings.TrimSpace(source.IconColorMode),
			IconColor:              strings.TrimSpace(source.IconColor),
			IconColorCustom:        strings.TrimSpace(source.IconColorCustom),
			PluginData:             append([]byte(nil), source.PluginData...),
		}
		if source.Algorithms != nil {
			record.Algorithms = &Algorithms{
				KeyExchanges: append([]string(nil), source.Algorithms.KeyExchanges...),
				Ciphers:      append([]string(nil), source.Algorithms.Ciphers...),
				MACs:         append([]string(nil), source.Algorithms.MACs...),
				HostKeys:     append([]string(nil), source.Algorithms.HostKeys...),
			}
		}
		if source.Port != 0 && (source.Port < 1 || source.Port > 65535) {
			result.Issues = append(result.Issues,
				issue(IssueInvalidPort, row, "port", itoa(source.Port)))
			record.Port = 0
		}
		if source.KeyPath != "" {
			record.KeyPath = DecodeMarkedField(source.KeyPath, MarkerKeyPath)
		}
		if source.Passphrase != "" {
			record.Passphrase = DecodeMarkedField(source.Passphrase, MarkerPassphrase)
		}
		if key, found := keys[record.KeyID]; found {
			record.KeyRef = key.ID
			if record.KeyPath == "" {
				record.KeyPath = strings.TrimSpace(key.FilePath)
			}
			record.KeyMaterial = key.PrivateKey
			if record.Passphrase == "" {
				record.Passphrase = key.Passphrase
			}
			record.KeyLabelHint = strings.TrimSpace(key.Label)
		}
		if source.Proxy != "" {
			decoded := DecodeMarkedField(source.Proxy, MarkerProxy)
			proxy, ok := parseProxy(decoded)
			if !ok {
				result.Issues = append(result.Issues,
					issue(IssueInvalidProxy, row, "proxy", decoded))
			} else {
				record.Proxy = proxy
			}
		}
		if source.ID != "" {
			recordIndexByID[source.ID] = len(result.Records)
		}
		var chain []string
		if source.HostChain != nil {
			chain = source.HostChain.HostIDs
		}
		pendingChains = append(pendingChains, chain)
		result.Records = append(result.Records, record)
	}
	for index, chain := range pendingChains {
		for _, target := range chain {
			if ref, found := recordIndexByID[target]; found && ref != index {
				result.Records[index].JumpRefs = appendUniqueInt(
					result.Records[index].JumpRefs, ref)
			}
		}
	}
	removeJumpCycles(&result)
	if len(result.Records) == 0 && !hasError(result.Issues) && !result.Family.HasData() {
		result.Issues = append(result.Issues, issue(IssueNothingParsed, 0, "", ""))
	}
	return result
}

func familyFromJSON(document jsonDocument) *Family {
	family := &Family{
		SnippetPackages: append([]string(nil), document.SnippetPackages...),
	}
	for _, group := range document.Groups {
		if path := normalizeGroup(group.Path); path != "" {
			family.Groups = append(family.Groups, path)
		}
	}
	for _, key := range document.Keys {
		family.Keys = append(family.Keys, FamilyKey{
			ID: key.ID, Label: strings.TrimSpace(key.Label), Type: key.Type,
			PublicKey: key.PublicKey, Certificate: key.Certificate,
			Source:     strings.ToLower(strings.TrimSpace(key.Source)),
			FilePath:   strings.TrimSpace(key.FilePath),
			PrivateKey: key.PrivateKey, Passphrase: key.Passphrase,
		})
	}
	for _, identity := range document.Identities {
		family.Identities = append(family.Identities, FamilyIdentity{
			ID: identity.ID, Label: strings.TrimSpace(identity.Label),
			Username:   strings.TrimSpace(identity.Username),
			AuthMethod: strings.ToLower(strings.TrimSpace(identity.AuthMethod)),
			KeyID:      identity.KeyID, HasPassword: identity.HasPassword,
			Password: identity.Password,
		})
	}
	for _, profile := range document.ProxyProfiles {
		family.ProxyProfiles = append(family.ProxyProfiles, FamilyProxyProfile{
			ID: profile.ID, Label: strings.TrimSpace(profile.Label),
			Config: Proxy{
				Type: strings.ToLower(strings.TrimSpace(profile.Config.Type)),
				Host: strings.TrimSpace(profile.Config.Host), Port: profile.Config.Port,
				Command: profile.Config.Command, Username: profile.Config.Username,
				HasPassword: profile.Config.HasPassword,
			},
			Password: profile.Password,
		})
	}
	for _, profile := range document.NetworkProfiles {
		family.NetworkProfiles = append(family.NetworkProfiles, FamilyNetworkProfile{
			ID:        profile.ID,
			Label:     strings.TrimSpace(profile.Label),
			Kind:      strings.ToLower(strings.TrimSpace(profile.Kind)),
			Tailscale: familyTailscaleNetwork(profile.Tailscale),
			WireGuard: familyWireGuardNetwork(profile.WireGuard),
		})
	}
	for _, known := range document.KnownHosts {
		family.KnownHosts = append(family.KnownHosts, FamilyKnownHost{
			Hostname: known.Hostname, Port: known.Port, KeyType: known.KeyType,
			PublicKey: known.PublicKey, Fingerprint: known.Fingerprint,
			IsCertificateAuthority: known.IsCertificateAuthority,
			DiscoveredAt:           known.DiscoveredAt, LastSeen: known.LastSeen,
			ConvertedToHostID: known.ConvertedToHostID,
		})
	}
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
	return family
}

// hasLegacyNoteEntries reports whether a legacy notes/noteGroups field carries
// data. Null or an empty array is stripped; any other value fails closed.
func hasLegacyNoteEntries(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return true
	}
	return len(entries) > 0
}

func normalizeTargetIDs(targets []string) []string {
	out := make([]string, 0, len(targets))
	seen := make(map[string]bool, len(targets))
	for _, target := range targets {
		target = strings.TrimSpace(target)
		if target == "" || seen[target] {
			continue
		}
		seen[target] = true
		out = append(out, target)
	}
	return out
}

// vncConfigFromJSON maps a portable VNC section onto the import record. A nil
// section stays nil so a non-VNC Host keeps no viewer configuration. A missing
// shared key means true: an older or hand-written document that lists only a
// few keys must not turn off sharing for every client.
func vncConfigFromJSON(config *jsonVNCConfig) *VNCConfig {
	if config == nil {
		return nil
	}
	shared := true
	if config.Shared != nil {
		shared = *config.Shared
	}
	return &VNCConfig{
		DisplayMode:                  strings.TrimSpace(config.DisplayMode),
		FitMode:                      strings.TrimSpace(config.FitMode),
		ViewOnly:                     config.ViewOnly,
		Shared:                       shared,
		CursorMode:                   strings.TrimSpace(config.CursorMode),
		PlaintextWarningAcknowledged: config.PlaintextWarningAcknowledged,
		WebSocket:                    config.WebSocket,
		WebSocketPath:                strings.TrimSpace(config.WebSocketPath),
		WebSocketSecure:              config.WebSocketSecure,
	}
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

func familyTailscaleNetwork(config *jsonTailscaleNetwork) *FamilyTailscaleNetwork {
	if config == nil {
		return nil
	}
	return &FamilyTailscaleNetwork{
		Hostname:   strings.TrimSpace(config.Hostname),
		ControlURL: strings.TrimSpace(config.ControlURL),
		Ephemeral:  config.Ephemeral,
		Tags:       append([]string(nil), config.Tags...),
		HasAuthKey: config.HasAuthKey,
		AuthKey:    config.AuthKey,
	}
}

func familyWireGuardNetwork(config *jsonWireGuardNetwork) *FamilyWireGuardNetwork {
	if config == nil {
		return nil
	}
	out := &FamilyWireGuardNetwork{
		Addresses:     append([]string(nil), config.Addresses...),
		DNS:           append([]string(nil), config.DNS...),
		MTU:           config.MTU,
		ListenPort:    config.ListenPort,
		HasPrivateKey: config.HasPrivateKey,
		PrivateKey:    config.PrivateKey,
		Peers:         make([]FamilyWireGuardPeer, 0, len(config.Peers)),
	}
	for _, peer := range config.Peers {
		out.Peers = append(out.Peers, FamilyWireGuardPeer{
			ID:                  peer.ID,
			PublicKey:           strings.TrimSpace(peer.PublicKey),
			Endpoint:            strings.TrimSpace(peer.Endpoint),
			AllowedIPs:          append([]string(nil), peer.AllowedIPs...),
			PersistentKeepalive: peer.PersistentKeepalive,
			HasPresharedKey:     peer.HasPresharedKey,
			PresharedKey:        peer.PresharedKey,
		})
	}
	return out
}
