package connection

import "testing"

// TestResolveProxyFollowsHostGlobalDirect is the route-resolution table: the
// Host wins over the app-wide default, and an explicit direct choice stops
// every inherited proxy.
func TestResolveProxyFollowsHostGlobalDirect(t *testing.T) {
	manual := &Proxy{Type: ProxyHTTP, Host: "manual.example.com", Port: 3128}
	known := func(id string) bool {
		return id == "host-profile" || id == "global-profile"
	}
	tests := []struct {
		name   string
		host   ProxySource
		global string
		want   ProxyChoice
	}{
		{
			name:   "host manual beats host profile and global",
			host:   ProxySource{Manual: manual, ProfileID: "host-profile"},
			global: "global-profile",
			want:   ProxyChoice{Manual: manual},
		},
		{
			name:   "host profile beats global",
			host:   ProxySource{ProfileID: "host-profile"},
			global: "global-profile",
			want:   ProxyChoice{ProfileID: "host-profile"},
		},
		{
			name:   "host direct beats its own proxy and the global default",
			host:   ProxySource{Direct: true, Manual: manual, ProfileID: "host-profile"},
			global: "global-profile",
			want:   ProxyChoice{Direct: true},
		},
		{
			name:   "global default applies to an unconfigured host",
			global: "global-profile",
			want:   ProxyChoice{ProfileID: "global-profile"},
		},
		{
			name:   "no global default restores a direct connection",
			global: "",
			want:   ProxyChoice{Direct: true},
		},
		{
			name:   "a blank global default is not a profile",
			global: "   ",
			want:   ProxyChoice{Direct: true},
		},
		{
			name:   "a deleted host profile falls through to the global default",
			host:   ProxySource{ProfileID: "deleted-host-profile"},
			global: "global-profile",
			want:   ProxyChoice{ProfileID: "global-profile"},
		},
		{
			name:   "a deleted global profile restores a direct connection",
			global: "deleted-global-profile",
			want:   ProxyChoice{Direct: true},
		},
		{
			name:   "explicit host direct stops inheritance despite a deleted profile",
			host:   ProxySource{Direct: true, ProfileID: "deleted-host-profile"},
			global: "global-profile",
			want:   ProxyChoice{Direct: true},
		},
		{
			name:   "a manual host proxy is not a profile reference",
			host:   ProxySource{Manual: manual, ProfileID: "deleted-host-profile"},
			global: "global-profile",
			want:   ProxyChoice{Manual: manual},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ResolveProxy(test.host, test.global, known)
			if got.Direct != test.want.Direct || got.ProfileID != test.want.ProfileID ||
				got.Manual != test.want.Manual {
				t.Fatalf("ResolveProxy = %+v, want %+v", got, test.want)
			}
		})
	}
}
