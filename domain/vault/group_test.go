package vault

import (
	"errors"
	"testing"
	"time"
)

// Assigning several Hosts at once is the drop of a marquee selection: every
// Host gets the group, keeps its own fields, and an invalid member fails the
// whole assignment instead of half-applying it.
func TestAssignHostsGroupAssignsEveryHostOrNone(t *testing.T) {
	at := time.Unix(1700000000, 0).UTC()
	hosts := []Host{
		{ID: "host-1", Label: "web-1", Hostname: "10.0.0.1", GroupID: "old", Group: "dev"},
		{ID: "host-2", Label: "web-2", Hostname: "10.0.0.2", Username: "deploy"},
	}
	assigned, err := AssignHostsGroup(hosts, "g-prod", at)
	if err != nil {
		t.Fatalf("AssignHostsGroup: %v", err)
	}
	if len(assigned) != len(hosts) {
		t.Fatalf("assigned %d Hosts, want %d", len(assigned), len(hosts))
	}
	for index, host := range assigned {
		if host.GroupID != "g-prod" || host.Group != "" {
			t.Fatalf("Host %d membership = %q/%q, want the group ID only", index, host.GroupID, host.Group)
		}
		if !host.UpdatedAt.Equal(at) {
			t.Fatalf("Host %d UpdatedAt = %v, want %v", index, host.UpdatedAt, at)
		}
	}
	if assigned[1].Username != "deploy" || assigned[0].Hostname != "10.0.0.1" {
		t.Fatalf("assignment changed other Host fields: %+v", assigned)
	}
	if hosts[0].GroupID != "old" || hosts[1].GroupID != "" {
		t.Fatalf("assignment mutated its input: %+v", hosts)
	}

	root, err := AssignHostsGroup(hosts, "", at)
	if err != nil {
		t.Fatalf("AssignHostsGroup root: %v", err)
	}
	if root[0].GroupID != "" || root[1].GroupID != "" {
		t.Fatalf("root assignment left a group: %+v", root)
	}
}

func TestAssignHostsGroupRejectsAHostWithoutIdentityOrADuplicate(t *testing.T) {
	at := time.Unix(1700000000, 0).UTC()
	if _, err := AssignHostsGroup([]Host{{Label: "no id"}}, "g-prod", at); err == nil {
		t.Fatal("AssignHostsGroup accepted a Host with no identity")
	} else {
		var invalid *ValidationError
		if !errors.As(err, &invalid) || invalid.Field != FieldGroup {
			t.Fatalf("error = %v, want a FieldGroup validation error", err)
		}
	}
	duplicate := []Host{{ID: "host-1"}, {ID: "host-1"}}
	if _, err := AssignHostsGroup(duplicate, "g-prod", at); err == nil {
		t.Fatal("AssignHostsGroup accepted the same Host twice")
	}
}

func TestNormalizeGroupDraftCanonicalizesAndValidates(t *testing.T) {
	draft, err := NormalizeGroupDraft(GroupDraft{
		Path:  "  prod\\ web//db ",
		Notes: "  note  ",
	})
	if err != nil {
		t.Fatalf("NormalizeGroupDraft: %v", err)
	}
	if draft.Path != "prod/web/db" {
		t.Fatalf("Path = %q, want prod/web/db", draft.Path)
	}
	if draft.Notes != "note" {
		t.Fatalf("normalized draft = %+v", draft)
	}

	cases := []struct {
		name  string
		draft GroupDraft
		field Field
		rule  Rule
	}{
		{"missing path", GroupDraft{Path: "   "}, FieldGroup, RuleRequired},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, err := NormalizeGroupDraft(test.draft)
			var invalid *ValidationError
			if !groupAsValidation(err, &invalid) {
				t.Fatalf("error = %v, want ValidationError", err)
			}
			if invalid.Field != test.field || invalid.Rule != test.rule {
				t.Fatalf("error = %+v, want %s/%s", invalid, test.field, test.rule)
			}
		})
	}
}

func TestGroupPathHelpers(t *testing.T) {
	got := GroupAncestors(" prod / web / db ")
	want := []string{"prod", "prod/web", "prod/web/db"}
	if len(got) != len(want) {
		t.Fatalf("ancestors = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ancestors = %v, want %v", got, want)
		}
	}
	if GroupName("prod/web/db") != "db" {
		t.Fatalf("GroupName = %q", GroupName("prod/web/db"))
	}
	if !IsGroupAtOrBelow("prod/web/db", "prod/web") ||
		IsGroupAtOrBelow("production", "prod") {
		t.Fatal("IsGroupAtOrBelow used a prefix instead of a path boundary")
	}
	if got := ReplaceGroupPrefix("prod/web/db", "prod/web", "prod/app"); got != "prod/app/db" {
		t.Fatalf("ReplaceGroupPrefix = %q", got)
	}
	if got := ReplaceGroupPrefix("prod/db", "prod/web", "prod/app"); got != "prod/db" {
		t.Fatalf("unrelated ReplaceGroupPrefix = %q", got)
	}
}

func TestParentGroupPathDropsTheLastSegment(t *testing.T) {
	for _, test := range []struct {
		path string
		want string
	}{
		{"prod/web/db", "prod/web"},
		{"prod/web", "prod"},
		{"prod", ""},
		{"", ""},
		{" prod / web / db ", "prod/web"},
		{"prod//web", "prod"},
	} {
		if got := ParentGroupPath(test.path); got != test.want {
			t.Errorf("ParentGroupPath(%q) = %q, want %q", test.path, got, test.want)
		}
	}
}

func groupAsValidation(err error, target **ValidationError) bool {
	invalid, ok := err.(*ValidationError)
	if ok {
		*target = invalid
	}
	return ok
}

func TestEnsureGroupAncestorsSynthesizesTheTree(t *testing.T) {
	groups := EnsureGroupAncestors(
		[]Group{{Path: " prod / web "}},
		[]string{"staging/db"},
	)
	byPath := make(map[string]Group, len(groups))
	for _, group := range groups {
		byPath[group.Path] = group
	}

	prod, ok := byPath["prod"]
	if !ok || prod.ID != GroupIDFromPath("prod") || prod.ParentID != "" || prod.Name != "prod" {
		t.Fatalf("prod = %+v, want a root implicit group", prod)
	}
	web, ok := byPath["prod/web"]
	if !ok || web.ParentID != prod.ID || web.Name != "web" {
		t.Fatalf("prod/web = %+v, want a child of prod", web)
	}
	for _, path := range []string{"staging", "staging/db"} {
		if _, ok := byPath[path]; !ok {
			t.Fatalf("implicit ancestor %q is missing: %+v", path, groups)
		}
	}
	if byPath["staging/db"].ParentID != byPath["staging"].ID {
		t.Fatalf("staging/db parent = %q, want %q",
			byPath["staging/db"].ParentID, byPath["staging"].ID)
	}
}

func TestResolveGroupTreeRenamesAndMovesWithoutChangingIdentity(t *testing.T) {
	nodes := []GroupTreeNode{
		{ID: "g-prod", Name: "Prod", OrderKey: 1},
		{ID: "g-web", ParentID: "g-prod", Name: "Web", OrderKey: 2},
	}
	before := ResolveGroupTree(nodes)
	if before["g-prod"] != "Prod" || before["g-web"] != "Prod/Web" {
		t.Fatalf("paths = %v", before)
	}

	// Rename the root and move the child to the Vault root. The IDs are the
	// same records, so no delete/insert is implied.
	nodes[0].Name = "Production"
	nodes[1].ParentID = ""
	after := ResolveGroupTree(nodes)
	if after["g-prod"] != "Production" || after["g-web"] != "Web" {
		t.Fatalf("paths after rename and move = %v", after)
	}
}

func TestResolveGroupTreeIsDeterministicForConflicts(t *testing.T) {
	nodes := []GroupTreeNode{
		{ID: "b", Name: "dup", OrderKey: 1},
		{ID: "a", Name: "dup", OrderKey: 2},
		// Two concurrent moves created a cycle.
		{ID: "c", ParentID: "d", Name: "c"},
		{ID: "d", ParentID: "c", Name: "d"},
		// A dangling parent and a self-link both become roots.
		{ID: "e", ParentID: "missing", Name: "e"},
		{ID: "f", ParentID: "f", Name: "f"},
	}
	paths := ResolveGroupTree(nodes)
	if paths["c"] != "c" || paths["d"] != "c/d" {
		t.Fatalf("cycle paths = %q, %q; want the smallest ID to become the root",
			paths["c"], paths["d"])
	}
	if paths["b"] != "dup" || paths["a"] != "dup (2)" {
		t.Fatalf("duplicate sibling paths = %q, %q", paths["b"], paths["a"])
	}
	if paths["e"] != "e" || paths["f"] != "f" {
		t.Fatalf("dangling and self-parent paths = %q, %q", paths["e"], paths["f"])
	}
}
