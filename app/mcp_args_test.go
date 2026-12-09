//go:build !ios && !android

package app

import (
	"reflect"
	"testing"

	appmcp "github.com/mslxl/natcatty/application/mcp"
)

func TestBoolArgAcceptsEveryCatalogSpelling(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  bool
	}{
		{name: "true", value: "true", want: true},
		{name: "true uppercase", value: "TRUE", want: true},
		{name: "one", value: "1", want: true},
		{name: "one padded", value: " 1 ", want: true},
		{name: "yes", value: "yes", want: true},
		{name: "yes mixed case", value: "Yes", want: true},
		{name: "native true", value: true, want: true},
		{name: "number one", value: float64(1), want: true},
		{name: "false", value: "false", want: false},
		{name: "false uppercase", value: "FALSE", want: false},
		{name: "zero", value: "0", want: false},
		{name: "zero padded", value: " 0 ", want: false},
		{name: "no", value: "no", want: false},
		{name: "no mixed case", value: "No", want: false},
		{name: "empty", value: "", want: false},
		{name: "spaces", value: "   ", want: false},
		{name: "native false", value: false, want: false},
		{name: "number zero", value: float64(0), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := boolArg(map[string]any{"key": tc.value}, "key")
			if err != nil {
				t.Fatalf("boolArg(%#v) error = %v", tc.value, err)
			}
			if got != tc.want {
				t.Fatalf("boolArg(%#v) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}

	if got, err := boolArg(map[string]any{}, "key"); err != nil || got {
		t.Fatalf("absent boolArg = (%v, %v), want (false, nil)", got, err)
	}
}

func TestBoolArgRejectsMalformedValues(t *testing.T) {
	values := []any{"maybe", "2", "t", "f", nil, []string{"true"}, map[string]any{}}
	for _, value := range values {
		if _, err := boolArg(map[string]any{"key": value}, "key"); err == nil {
			t.Fatalf("boolArg(%#v) did not fail", value)
		}
	}
}

func TestStringSliceArgAcceptsEveryCatalogArrayForm(t *testing.T) {
	cases := []struct {
		name       string
		value      any
		allowComma bool
		want       []string
	}{
		{name: "json array", value: `["a","b"]`, allowComma: true, want: []string{"a", "b"}},
		{name: "json array padded", value: `  ["a", "b"]  `, allowComma: true, want: []string{"a", "b"}},
		{name: "json array without comma fallback", value: `["a","b"]`, allowComma: false, want: []string{"a", "b"}},
		{name: "comma list", value: "a, b , ", allowComma: true, want: []string{"a", "b"}},
		{name: "native array", value: []any{"a", " b ", ""}, allowComma: true, want: []string{"a", "b"}},
		{name: "native string slice", value: []string{"a", "b"}, allowComma: false, want: []string{"a", "b"}},
		{name: "empty string", value: "", allowComma: false, want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := stringSliceArg(map[string]any{"key": tc.value}, "key", tc.allowComma)
			if err != nil {
				t.Fatalf("stringSliceArg(%#v) error = %v", tc.value, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("stringSliceArg(%#v) = %#v, want %#v", tc.value, got, tc.want)
			}
		})
	}

	if got, err := stringSliceArg(map[string]any{}, "key", true); err != nil || got != nil {
		t.Fatalf("absent stringSliceArg = (%#v, %v), want (nil, nil)", got, err)
	}
}

func TestStringSliceArgRejectsMalformedValues(t *testing.T) {
	cases := []struct {
		name       string
		value      any
		allowComma bool
	}{
		{name: "broken json", value: `["a"`, allowComma: true},
		{name: "json with non strings", value: `[1,2]`, allowComma: true},
		{name: "number", value: float64(42), allowComma: true},
		{name: "nil", value: nil, allowComma: true},
		{name: "comma list when disallowed", value: "a,b", allowComma: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := stringSliceArg(map[string]any{"key": tc.value}, "key", tc.allowComma); err == nil {
				t.Fatalf("stringSliceArg(%#v) did not fail", tc.value)
			}
		})
	}
}

// The handlers must route malformed catalog arguments through the shared
// invalid-argument result instead of silently treating them as false or empty.
func TestMCPHandlersRejectMalformedCatalogArguments(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	cases := []struct {
		name      string
		tool      string
		arguments map[string]any
	}{
		{
			name: "host create malformed dryRun",
			tool: "vault_hosts_create",
			arguments: map[string]any{
				"hosts": `[{"hostname":"decode.example"}]`, "dryRun": "sometimes",
			},
		},
		{
			name: "host create malformed host tags",
			tool: "vault_hosts_create",
			arguments: map[string]any{
				"hosts": `[{"hostname":"decode.example","tags":"[not-json"}]`,
			},
		},
		{
			name:      "host update malformed tags",
			tool:      "vault_hosts_update",
			arguments: map[string]any{"hostId": string(fixture.host.ID), "tags": "[not-json"},
		},
		{
			name:      "host update malformed savePassword",
			tool:      "vault_hosts_update",
			arguments: map[string]any{"hostId": string(fixture.host.ID), "savePassword": "maybe"},
		},
		{
			name: "snippet create malformed targetsAllHosts",
			tool: "snippets_create",
			arguments: map[string]any{
				"label": "decode snippet", "content": "echo hi", "targetsAllHosts": "sometimes",
			},
		},
		{
			name: "snippet create malformed targets",
			tool: "snippets_create",
			arguments: map[string]any{
				"label": "decode snippet", "content": "echo hi", "targets": "[not-json",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := callMCPTool(t, fixture, tc.tool, tc.arguments)
			requireMCPWriteCode(t, tc.tool, result, appmcp.CodeInvalidArgument)
		})
	}
}

// Successful calls keep working for the additional lenient spellings.
func TestMCPHandlersAcceptLenientCatalogArguments(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	dryRun := callMCPTool(t, fixture, "vault_hosts_create", map[string]any{
		"hosts":  `[{"hostname":"lenient.example","tags":"alpha, beta"}]`,
		"dryRun": "yes",
	})
	requireMCPWriteOK(t, "vault_hosts_create", dryRun)
	if dryRun["dryRun"] != true {
		t.Fatalf("dryRun = %v, want true", dryRun["dryRun"])
	}

	snippet := callMCPTool(t, fixture, "snippets_create", map[string]any{
		"label": "lenient snippet", "content": "echo hi",
		"tags": `["alpha","beta"]`, "targetsAllHosts": "1",
	})
	requireMCPWriteOK(t, "snippets_create", snippet)
	if snippet["targetsAllHosts"] != true {
		t.Fatalf("targetsAllHosts = %v, want true", snippet["targetsAllHosts"])
	}
	tags, _ := snippet["tags"].([]string)
	if !reflect.DeepEqual(tags, []string{"alpha", "beta"}) {
		t.Fatalf("tags = %#v, want [alpha beta]", snippet["tags"])
	}
}
