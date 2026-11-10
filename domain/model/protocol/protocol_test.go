package protocol

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestBuiltinsAreUniqueAndResolvable keeps the registry the single source of
// truth: every built-in ID resolves to its own descriptor, and the display
// order has no duplicate.
func TestBuiltinsAreUniqueAndResolvable(t *testing.T) {
	seen := make(map[ID]bool)
	for _, descriptor := range Builtins() {
		if descriptor.ID == "" {
			t.Fatalf("a built-in descriptor has no ID: %+v", descriptor)
		}
		if seen[descriptor.ID] {
			t.Fatalf("duplicate built-in protocol %q", descriptor.ID)
		}
		seen[descriptor.ID] = true
		resolved, ok := Resolve(descriptor.ID)
		if !ok || resolved != descriptor {
			t.Fatalf("Resolve(%q) = %+v, %v; want %+v", descriptor.ID, resolved, ok, descriptor)
		}
	}
	for _, id := range []ID{SSH, Telnet, VNC} {
		if !seen[id] {
			t.Fatalf("built-in protocol %q is missing", id)
		}
	}
	// Mosh and ET are SSH transports, not Host protocols. "local" is not a
	// saved Host protocol either.
	for _, id := range []ID{"local", "mosh", "et"} {
		if seen[id] {
			t.Fatalf("%q must not be a built-in Host protocol", id)
		}
		if descriptor, ok := Resolve(id); ok {
			t.Fatalf("Resolve(%q) = %+v, want no descriptor", id, descriptor)
		}
	}
}

// TestBuiltinsResolveToTheirTransportFacts pins the values the Host editor,
// validation, and transport selection read.
func TestBuiltinsResolveToTheirTransportFacts(t *testing.T) {
	tests := []struct {
		id           ID
		transport    Transport
		defaultPort  int
		usesSSHAuth  bool
		groupDefault bool
		hostProtocol bool
	}{
		{SSH, TransportSSH, 22, true, true, true},
		{Telnet, TransportTelnet, 23, false, true, true},
		{VNC, TransportVNC, 5900, false, true, true},
		{Local, TransportLocal, 0, false, false, false},
		{Mosh, TransportMosh, 22, true, false, false},
		{ET, TransportET, 22, true, false, false},
		{Serial, TransportSerial, 0, false, false, false},
	}
	for _, test := range tests {
		t.Run(string(test.id), func(t *testing.T) {
			descriptor, ok := Lookup(test.id)
			if !ok {
				t.Fatalf("Lookup(%q) did not resolve a built-in", test.id)
			}
			if descriptor.Transport != test.transport ||
				descriptor.DefaultPort != test.defaultPort ||
				descriptor.SSHAuth != test.usesSSHAuth ||
				descriptor.GroupDefault != test.groupDefault ||
				descriptor.HostProtocol != test.hostProtocol {
				t.Fatalf("descriptor = %+v, want transport=%q port=%d ssh=%v group=%v host=%v",
					descriptor, test.transport, test.defaultPort, test.usesSSHAuth,
					test.groupDefault, test.hostProtocol)
			}
			if !descriptor.Builtin() || descriptor.ProviderOwned() {
				t.Fatalf("built-in descriptor classified as builtin=%v provider=%v",
					descriptor.Builtin(), descriptor.ProviderOwned())
			}
			if !Reserved(test.id) {
				t.Fatalf("Reserved(%q) = false, want true", test.id)
			}
		})
	}
}

// TestCapabilities pins the matrix the Vault editor, the transports, and the
// connectors read. A change here is a product decision, not an incidental
// refactor.
func TestCapabilities(t *testing.T) {
	tests := []struct {
		name      string
		protocol  ID
		transport Transport
		port      int
		sshAuth   bool
		file      bool
		forward   bool
		monitor   bool
		proxy     bool
		x11       bool
		plaintext bool
	}{
		{"ssh", SSH, TransportSSH, 22, true, true, true, true, true, true, false},
		// The Telnet target has no SSH handshake or SSH application channel,
		// but its route can still run through SSH jumps and a proxy.
		{"telnet", Telnet, TransportTelnet, 23, false, false, false, false, true, false, true},
		// VNC is a pixel stream: no SSH application channel, but the route can
		// still run through SSH jumps and a proxy. Plain RFB is unencrypted.
		{"vnc", VNC, TransportVNC, 5900, false, false, false, false, true, false, true},
		// Mosh and ET bootstrap over SSH: they keep SSH authentication and
		// routing but have no SFTP or X11 channel.
		{"mosh", "", TransportMosh, 22, true, false, true, true, true, false, false},
		{"et", "", TransportET, 22, true, false, true, true, true, false, false},
	}
	for _, test := range tests {
		var descriptor Descriptor
		var ok bool
		if test.protocol != "" {
			descriptor, ok = Resolve(test.protocol)
		} else {
			descriptor, ok = DescriptorForTransport(test.transport)
		}
		if !ok {
			t.Fatalf("%s: descriptor resolution failed", test.name)
		}
		if descriptor.Transport != test.transport || descriptor.DefaultPort != test.port {
			t.Fatalf("%s transport/port = %q/%d, want %q/%d",
				test.name, descriptor.Transport, descriptor.DefaultPort, test.transport, test.port)
		}
		got := []bool{
			descriptor.SSHAuth, descriptor.FileTransfer,
			descriptor.Forwarding, descriptor.Monitoring, descriptor.Proxy, descriptor.X11,
			descriptor.Plaintext,
		}
		want := []bool{
			test.sshAuth, test.file, test.forward,
			test.monitor, test.proxy, test.x11, test.plaintext,
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s capability %d = %v, want %v (all: %+v)",
					test.name, i, got[i], want[i], descriptor)
			}
		}
	}
}

func TestResolveRejectsUnknownIDs(t *testing.T) {
	for _, id := range []ID{"", "serial", "telnet-plugin", "SSH", "local", "mosh", "et"} {
		if descriptor, ok := Resolve(id); ok {
			t.Fatalf("Resolve(%q) = %+v, want no descriptor", id, descriptor)
		}
	}
}

func TestDescriptorForTransportRejectsUnknown(t *testing.T) {
	for _, transport := range []Transport{"", "serial", "ssh2", "SSH"} {
		if descriptor, ok := DescriptorForTransport(transport); ok {
			t.Fatalf("DescriptorForTransport(%q) = %+v, want no descriptor", transport, descriptor)
		}
	}
}

func TestHostEligibility(t *testing.T) {
	for _, id := range []ID{SSH, Telnet, VNC} {
		if !ValidHostID(id) {
			t.Fatalf("ValidHostID(%q) = false, want a Host protocol", id)
		}
	}
	// Removed protocol IDs are not Host protocols and get no compatibility
	// mapping.
	for _, id := range []ID{"", "serial", "local", "mosh", "et"} {
		if ValidHostID(id) {
			t.Fatalf("ValidHostID(%q) = true, want rejection", id)
		}
	}
}

func TestProviderIDsUseTheNamespacedShape(t *testing.T) {
	valid := []ID{
		"x-acme-loopback",
		"x-a-b",
		"x-publisher-name",
		"x-acme2-name3",
	}
	for _, id := range valid {
		if !ValidProviderID(id) {
			t.Errorf("ValidProviderID(%q) = false, want true", id)
		}
		if !ValidHostID(id) {
			t.Errorf("ValidHostID(%q) = false, want true", id)
		}
		if Reserved(id) {
			t.Errorf("Reserved(%q) = true, want false", id)
		}
	}

	invalid := []ID{
		"",
		"gopher",
		"x",
		"x-",
		"x-name",
		"x--name",
		"x-publisher-",
		"X-acme-loop",
		"x-Acme-loop",
		"x-acme_loop",
		"x-acme.loop",
		"x-acme loop",
		ID("x-" + strings.Repeat("a", MaxIDLength)),
	}
	for _, id := range invalid {
		if ValidProviderID(id) {
			t.Errorf("ValidProviderID(%q) = true, want false", id)
		}
		if ValidHostID(id) {
			t.Errorf("ValidHostID(%q) = true, want false", id)
		}
	}
}

func TestValidHostIDRejectsReservedNonHostProtocols(t *testing.T) {
	if ValidHostID(Serial) {
		t.Fatal("ValidHostID accepted serial, which is reserved but not a Host protocol")
	}
}

func TestRegisterRejectsBuiltinAndDuplicateProviderIDs(t *testing.T) {
	registry := NewBuiltinRegistry()

	for _, id := range []ID{SSH, Telnet, VNC, Local, Mosh, ET, Serial} {
		err := registry.Register(Descriptor{ID: id, Transport: TransportPlugin, Plugin: "acme"})
		if !errors.Is(err, ErrReservedProtocol) {
			t.Fatalf("Register(%q) error = %v, want ErrReservedProtocol", id, err)
		}
	}

	descriptor := Descriptor{
		ID: "x-acme-loop", Transport: TransportPlugin,
		HostProtocol: true, Plugin: "acme.loop",
	}
	if err := registry.Register(descriptor); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := registry.Register(descriptor); !errors.Is(err, ErrDuplicateProtocol) {
		t.Fatalf("second Register error = %v, want ErrDuplicateProtocol", err)
	}
}

func TestRegisterRejectsDescriptorsThisHostCannotUse(t *testing.T) {
	registry := NewBuiltinRegistry()
	tests := []struct {
		name       string
		descriptor Descriptor
	}{
		{"empty id", Descriptor{Transport: TransportPlugin}},
		{"malformed id", Descriptor{ID: "acme-loop", Transport: TransportPlugin}},
		{"unknown transport", Descriptor{ID: "x-acme-loop", Transport: "carrier-pigeon"}},
		{"provider on a builtin transport", Descriptor{ID: "x-acme-loop", Transport: TransportSSH}},
		{"negative port", Descriptor{ID: "x-acme-loop", Transport: TransportPlugin, DefaultPort: -1}},
		{"port too large", Descriptor{ID: "x-acme-loop", Transport: TransportPlugin, DefaultPort: 65536}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := registry.Register(test.descriptor); !errors.Is(err, ErrInvalidProtocol) {
				t.Fatalf("Register error = %v, want ErrInvalidProtocol", err)
			}
		})
	}
}

func TestRegistryListingsAreSorted(t *testing.T) {
	registry := NewBuiltinRegistry()
	for _, id := range []ID{"x-zeta-z", "x-alpha-a", "x-mid-m"} {
		if err := registry.Register(Descriptor{
			ID: id, Transport: TransportPlugin, HostProtocol: true, Plugin: "acme",
		}); err != nil {
			t.Fatalf("Register(%q): %v", id, err)
		}
	}
	ids := registry.IDs()
	if !slices.IsSorted(ids) {
		t.Fatalf("IDs() = %v, want lexical order", ids)
	}
	if ids[0] != "et" || ids[len(ids)-1] != "x-zeta-z" {
		t.Fatalf("IDs() = %v, want the built-ins and providers in lexical order", ids)
	}
	descriptors := registry.Descriptors()
	for i := 1; i < len(descriptors); i++ {
		if descriptors[i-1].ID >= descriptors[i].ID {
			t.Fatalf("Descriptors() is not strictly sorted at %d: %+v", i, descriptors)
		}
	}
}

func TestRegistryIsSafeForConcurrentReadsAndWrites(t *testing.T) {
	registry := NewBuiltinRegistry()
	const count = 64
	var wait sync.WaitGroup
	wait.Add(count)
	for i := 0; i < count; i++ {
		go func(i int) {
			defer wait.Done()
			id := ID(fmt.Sprintf("x-publisher-name%d", i))
			if err := registry.Register(Descriptor{
				ID: id, Transport: TransportPlugin, HostProtocol: true, Plugin: "acme",
			}); err != nil {
				t.Errorf("Register(%q): %v", id, err)
				return
			}
			if _, ok := registry.Resolve(id); !ok {
				t.Errorf("Resolve(%q) did not find the registration", id)
			}
			_ = registry.IDs()
			_ = registry.Descriptors()
		}(i)
	}
	wait.Wait()

	if got := registry.Len(); got != count+len(BuiltinIDs()) {
		t.Fatalf("Len() = %d, want %d", got, count+len(BuiltinIDs()))
	}
}

func TestConcurrentDuplicateRegistrationHasOneWinner(t *testing.T) {
	registry := NewRegistry()
	descriptor := Descriptor{
		ID: "x-acme-loop", Transport: TransportPlugin, HostProtocol: true, Plugin: "acme",
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			results <- registry.Register(descriptor)
		}()
	}
	close(start)

	var accepted, rejected int
	for i := 0; i < 2; i++ {
		switch err := <-results; {
		case err == nil:
			accepted++
		case errors.Is(err, ErrDuplicateProtocol):
			rejected++
		default:
			t.Fatalf("Register error = %v, want nil or ErrDuplicateProtocol", err)
		}
	}
	if accepted != 1 || rejected != 1 {
		t.Fatalf("accepted=%d rejected=%d, want exactly one of each", accepted, rejected)
	}
}
