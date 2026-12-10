package builtin

import (
	"strings"
	"testing"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
)

// The path tree groups output lines by directory: a file is a leaf, and a
// directory node holds the files printed under it.
func TestGitStatusTreeGroupsEntriesByDirectory(t *testing.T) {
	l := lens.ByID("git.status")
	state, err := l.Open(model.Cmd{Program: "git", Args: []string{"status", "--short"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{" M a.go", "?? dir/b.txt"} {
		if err := l.Line(state, model.Line{Text: line}); err != nil {
			t.Fatal(err)
		}
	}
	node, err := l.View(state)
	if err != nil {
		t.Fatal(err)
	}
	card, ok := node.(lens.Card)
	if !ok {
		t.Fatalf("view = %T, want lens.Card", node)
	}
	section, ok := card.Children[0].(lens.Section)
	if !ok {
		t.Fatalf("card child = %T, want lens.Section", card.Children[0])
	}
	tree, ok := section.Children[1].(lens.Tree)
	if !ok {
		t.Fatalf("section child = %T, want lens.Tree", section.Children[1])
	}
	if len(tree.Nodes) != 2 {
		t.Fatalf("tree nodes = %d, want the file and the directory", len(tree.Nodes))
	}
	if file := tree.Nodes[0]; file.Label[0].Text != "a.go" {
		t.Fatalf("file node = %q, want a.go", spanText(file.Label))
	}
	dir := tree.Nodes[1]
	if dir.Label[0].Text != "dir" {
		t.Fatalf("directory node = %q, want dir", spanText(dir.Label))
	}
	if len(dir.Children) != 1 || dir.Children[0].Label[0].Text != "b.txt" {
		t.Fatalf("directory child = %+v, want b.txt", dir.Children)
	}
}

// The count table is sorted by path while grep prints its files in the order
// given.
func TestGrepCountRowsSortedByPath(t *testing.T) {
	l := lens.ByID("search.grep")
	state, err := l.Open(model.Cmd{Program: "grep", Args: []string{"-c", "foo", "b.txt", "a.txt"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"b.txt:2", "a.txt:1"} {
		if err := l.Line(state, model.Line{Text: line}); err != nil {
			t.Fatal(err)
		}
	}
	node, err := l.View(state)
	if err != nil {
		t.Fatal(err)
	}
	card, ok := node.(lens.Card)
	if !ok {
		t.Fatalf("view = %T, want lens.Card", node)
	}
	table, ok := card.Children[0].(lens.Table)
	if !ok {
		t.Fatalf("card child = %T, want lens.Table", card.Children[0])
	}
	if len(table.Rows) != 2 || spanText(table.Rows[0][0].Spans) != "a.txt" {
		t.Fatalf("rows = %+v, want a.txt first (sorted)", table.Rows)
	}
	if got := spanText(table.Rows[0][1].Spans); got != "1" {
		t.Fatalf("a.txt count = %q, want 1", got)
	}
	if got := spanText(table.Rows[1][1].Spans); got != "2" {
		t.Fatalf("b.txt count = %q, want 2", got)
	}
}

// A table view draws one row per output line, but a rule or a footer is not a
// row.
func TestViewTableSkipsRulesAndFooters(t *testing.T) {
	l := lens.ByID("view.table")
	state, err := l.Open(model.Cmd{Program: "column", Args: []string{"-t"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"id | name",
		"---+------",
		" 1 | a",
		" 2 | b",
		"(2 rows)",
	} {
		if err := l.Line(state, model.Line{Text: line}); err != nil {
			t.Fatal(err)
		}
	}
	node, err := l.View(state)
	if err != nil {
		t.Fatal(err)
	}
	table, ok := node.(lens.Table)
	if !ok {
		t.Fatalf("view = %T, want lens.Table", node)
	}
	if len(table.Rows) != 2 {
		t.Fatalf("rows = %d, want the rule and footer skipped", len(table.Rows))
	}
	if got, want := spanText(table.Rows[0][0].Spans), "1"; got != want {
		t.Fatalf("first row id = %q, want %q", got, want)
	}
	if got, want := spanText(table.Rows[1][1].Spans), "b"; got != want {
		t.Fatalf("second row name = %q, want %q", got, want)
	}
}

// docker's ps table draws one row per container from the captured columns.
func TestDockerTableParsesPSRows(t *testing.T) {
	l := lens.ByID("docker.table")
	state, err := l.Open(model.Cmd{Program: "docker", Args: []string{"ps"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	header := "CONTAINER ID  IMAGE  COMMAND  CREATED  STATUS  PORTS  NAMES"
	starts := dockerColStarts(header)
	row := []byte(strings.Repeat(" ", len(header)))
	for i, v := range []string{"abc123", "nginx", `"nginx"`, "1h ago", "Up 1h", "80/tcp", "web"} {
		copy(row[starts[i]:], v)
	}
	for _, line := range []string{header, string(row)} {
		if err := l.Line(state, model.Line{Text: line}); err != nil {
			t.Fatal(err)
		}
	}
	node, err := l.View(state)
	if err != nil {
		t.Fatal(err)
	}
	table, ok := node.(lens.Table)
	if !ok {
		t.Fatalf("view = %T, want lens.Table", node)
	}
	if len(table.Rows) != 1 {
		t.Fatalf("rows = %d, want one container", len(table.Rows))
	}
	if got := spanText(table.Rows[0][0].Spans); got != "abc123" {
		t.Fatalf("container id = %q, want abc123", got)
	}
	if got := spanText(table.Rows[0][6].Spans); got != "web" {
		t.Fatalf("container name = %q, want web", got)
	}
}

// ps's header names the columns and each process line becomes a table row.
func TestSysPSParsesRows(t *testing.T) {
	l := lens.ByID("sys.ps")
	state, err := l.Open(model.Cmd{Program: "ps"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"USER  PID %CPU %MEM STAT COMMAND",
		"me    123  1.0  0.5 S    zsh",
	} {
		if err := l.Line(state, model.Line{Text: line}); err != nil {
			t.Fatal(err)
		}
	}
	node, err := l.View(state)
	if err != nil {
		t.Fatal(err)
	}
	table, ok := node.(lens.Table)
	if !ok {
		t.Fatalf("view = %T, want lens.Table", node)
	}
	if len(table.Rows) != 1 {
		t.Fatalf("rows = %d, want one process", len(table.Rows))
	}
	if got := spanText(table.Rows[0][0].Spans); got != "123" {
		t.Fatalf("pid = %q, want 123", got)
	}
	if got := spanText(table.Rows[0][1].Spans); got != "zsh" {
		t.Fatalf("command = %q, want zsh", got)
	}
}

// df's header names the columns and each filesystem line becomes a table row.
func TestSysDFParsesRows(t *testing.T) {
	l := lens.ByID("sys.df")
	state, err := l.Open(model.Cmd{Program: "df"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"Filesystem  Size  Used Avail Capacity  Mounted on",
		"/dev/disk1s1  100G  50G  50G  50%  /",
	} {
		if err := l.Line(state, model.Line{Text: line}); err != nil {
			t.Fatal(err)
		}
	}
	node, err := l.View(state)
	if err != nil {
		t.Fatal(err)
	}
	table, ok := node.(lens.Table)
	if !ok {
		t.Fatalf("view = %T, want lens.Table", node)
	}
	if len(table.Rows) != 1 {
		t.Fatalf("rows = %d, want one filesystem", len(table.Rows))
	}
	if got := spanText(table.Rows[0][0].Spans); got != "/dev/disk1s1" {
		t.Fatalf("filesystem = %q, want /dev/disk1s1", got)
	}
	if got := spanText(table.Rows[0][6].Spans); got != "/" {
		t.Fatalf("mount = %q, want /", got)
	}
}

// git branch draws one row per branch.
func TestGitBranchParsesRows(t *testing.T) {
	l := lens.ByID("git.branch")
	state, err := l.Open(model.Cmd{Program: "git", Args: []string{"branch", "-v"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"* main  abc1234 msg", "  dev   def5678 msg"} {
		if err := l.Line(state, model.Line{Text: line}); err != nil {
			t.Fatal(err)
		}
	}
	node, err := l.View(state)
	if err != nil {
		t.Fatal(err)
	}
	table, ok := node.(lens.Table)
	if !ok {
		t.Fatalf("view = %T, want lens.Table", node)
	}
	if len(table.Rows) != 2 {
		t.Fatalf("rows = %d, want two branches", len(table.Rows))
	}
	if got := spanText(table.Rows[0][0].Spans); got != "* main" {
		t.Fatalf("current branch = %q, want * main", got)
	}
	if got := spanText(table.Rows[1][0].Spans); got != "dev" {
		t.Fatalf("branch = %q, want dev", got)
	}
}

// git remote draws one row per remote (or per fetch/push URL).
func TestGitRemoteParsesRows(t *testing.T) {
	l := lens.ByID("git.remote")
	state, err := l.Open(model.Cmd{Program: "git", Args: []string{"remote", "-v"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"origin\thttps://example.com/repo.git (fetch)",
		"origin\thttps://example.com/repo.git (push)",
	} {
		if err := l.Line(state, model.Line{Text: line}); err != nil {
			t.Fatal(err)
		}
	}
	node, err := l.View(state)
	if err != nil {
		t.Fatal(err)
	}
	table, ok := node.(lens.Table)
	if !ok {
		t.Fatalf("view = %T, want lens.Table", node)
	}
	if len(table.Rows) != 2 {
		t.Fatalf("rows = %d, want the fetch and push URLs", len(table.Rows))
	}
	if got := spanText(table.Rows[0][0].Spans); got != "origin" {
		t.Fatalf("remote name = %q, want origin", got)
	}
	if got := spanText(table.Rows[0][1].Spans); got != "https://example.com/repo.git" {
		t.Fatalf("remote url = %q, want https://example.com/repo.git", got)
	}
	if got := spanText(table.Rows[1][2].Spans); got != "(push)" {
		t.Fatalf("remote kind = %q, want (push)", got)
	}
}

// uv run executes an arbitrary program; the pip view must not claim it. The
// package table plus the ANSI "Output" section it drew repeated every progress
// frame that program printed, so `uv run babeldoc` looked like a flickering
// wall of rows.
func TestUVRunIsNotAPackageCommand(t *testing.T) {
	l := lens.ByID("py.pkg")
	if l == nil {
		t.Fatal("py.pkg lens is not registered")
	}
	for _, args := range [][]string{
		{"run", "babeldoc"},
		{"build"},
		{"publish"},
	} {
		if l.Match(model.Cmd{Program: "uv", Args: args}) {
			t.Fatalf("py.pkg claimed uv %v", args)
		}
	}
	for _, args := range [][]string{
		{"pip", "list"},
		{"add", "requests"},
		{"sync"},
	} {
		if !l.Match(model.Cmd{Program: "uv", Args: args}) {
			t.Fatalf("py.pkg did not claim uv %v", args)
		}
	}
}
