package builtin

import (
	"strings"
	"testing"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
)

// The path tree groups output lines by directory, so a leaf names the line it
// was printed on and a directory names every line under it.
func TestGitStatusTreeNamesEachEntrysLine(t *testing.T) {
	l := lens.ByID("git.status")
	state, err := l.Open(model.Cmd{Program: "git", Args: []string{"status", "--short"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{" M a.go", "?? dir/b.txt"} {
		if err := l.Line(state, model.Line{Text: line, Index: i}); err != nil {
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
	if file := tree.Nodes[0]; file.Label[0].Text != "a.go" || file.Src != lens.LineSrc(0) {
		t.Fatalf("file node = %q %+v, want a.go on line 0", spanText(file.Label), file.Src)
	}
	dir := tree.Nodes[1]
	if dir.Label[0].Text != "dir" || dir.Src != lens.LineSrc(1) {
		t.Fatalf("directory node = %q %+v, want dir on line 1", spanText(dir.Label), dir.Src)
	}
	if len(dir.Children) != 1 || dir.Children[0].Src != lens.LineSrc(1) {
		t.Fatalf("directory child = %+v, want b.txt on line 1", dir.Children)
	}
}

// The count table is sorted by path while grep prints its files in the order
// given, so each row must name its own output line rather than its position.
func TestGrepCountRowsKeepTheirOutputLines(t *testing.T) {
	l := lens.ByID("search.grep")
	state, err := l.Open(model.Cmd{Program: "grep", Args: []string{"-c", "foo", "b.txt", "a.txt"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{"b.txt:2", "a.txt:1"} {
		if err := l.Line(state, model.Line{Text: line, Index: i}); err != nil {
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
	want := []lens.Src{lens.LineSrc(1), lens.LineSrc(0)}
	if len(table.RowSrc) != len(want) {
		t.Fatalf("row sources = %d, want %d", len(table.RowSrc), len(want))
	}
	for i := range want {
		if table.RowSrc[i] != want[i] {
			t.Fatalf("row %d source = %+v, want %+v", i, table.RowSrc[i], want[i])
		}
	}
}

// A table view draws one row per output line, but a rule or a footer is not a
// row: the head names the header's line and each row the line it was printed
// on, so a pointer on the table maps back to the raw output exactly.
func TestViewTableRowsKeepTheirOutputLines(t *testing.T) {
	l := lens.ByID("view.table")
	state, err := l.Open(model.Cmd{Program: "column", Args: []string{"-t"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{
		"id | name",
		"---+------",
		" 1 | a",
		" 2 | b",
		"(2 rows)",
	} {
		if err := l.Line(state, model.Line{Text: line, Index: i}); err != nil {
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
	if table.HeadSrc != lens.LineSrc(0) {
		t.Fatalf("head source = %+v, want line 0", table.HeadSrc)
	}
	want := []lens.Src{lens.LineSrc(2), lens.LineSrc(3)}
	if len(table.RowSrc) != len(want) {
		t.Fatalf("row sources = %d, want %d", len(table.RowSrc), len(want))
	}
	for i := range want {
		if table.RowSrc[i] != want[i] {
			t.Fatalf("row %d source = %+v, want %+v", i, table.RowSrc[i], want[i])
		}
	}
}

// docker's ps table draws one row per container, so each row names the output
// line it was printed on and the head names the header line.
func TestDockerTableRowsKeepTheirOutputLines(t *testing.T) {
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
	for i, line := range []string{header, string(row)} {
		if err := l.Line(state, model.Line{Text: line, Index: i}); err != nil {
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
	if len(table.Rows) != 1 || table.HeadSrc != lens.LineSrc(0) {
		t.Fatalf("rows = %d head = %+v, want one row under line 0", len(table.Rows), table.HeadSrc)
	}
	if len(table.RowSrc) != 1 || table.RowSrc[0] != lens.LineSrc(1) {
		t.Fatalf("row sources = %+v, want line 1", table.RowSrc)
	}
}

// ps draws one row per process, so each row names the output line it came
// from and the head names ps's header line.
func TestSysPSRowsKeepTheirOutputLines(t *testing.T) {
	l := lens.ByID("sys.ps")
	state, err := l.Open(model.Cmd{Program: "ps"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{
		"USER  PID %CPU %MEM STAT COMMAND",
		"me    123  1.0  0.5 S    zsh",
	} {
		if err := l.Line(state, model.Line{Text: line, Index: i}); err != nil {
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
	if len(table.Rows) != 1 || table.HeadSrc != lens.LineSrc(0) {
		t.Fatalf("rows = %d head = %+v, want one row under line 0", len(table.Rows), table.HeadSrc)
	}
	if len(table.RowSrc) != 1 || table.RowSrc[0] != lens.LineSrc(1) {
		t.Fatalf("row sources = %+v, want line 1", table.RowSrc)
	}
}

// df draws one row per filesystem, so each row names the output line it came
// from and the head names df's header line.
func TestSysDFRowsKeepTheirOutputLines(t *testing.T) {
	l := lens.ByID("sys.df")
	state, err := l.Open(model.Cmd{Program: "df"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{
		"Filesystem  Size  Used Avail Capacity  Mounted on",
		"/dev/disk1s1  100G  50G  50G  50%  /",
	} {
		if err := l.Line(state, model.Line{Text: line, Index: i}); err != nil {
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
	if len(table.Rows) != 1 || table.HeadSrc != lens.LineSrc(0) {
		t.Fatalf("rows = %d head = %+v, want one row under line 0", len(table.Rows), table.HeadSrc)
	}
	if len(table.RowSrc) != 1 || table.RowSrc[0] != lens.LineSrc(1) {
		t.Fatalf("row sources = %+v, want line 1", table.RowSrc)
	}
}

// git branch draws one row per branch, so each row names the output line it
// was printed on.
func TestGitBranchRowsKeepTheirOutputLines(t *testing.T) {
	l := lens.ByID("git.branch")
	state, err := l.Open(model.Cmd{Program: "git", Args: []string{"branch", "-v"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{"* main  abc1234 msg", "  dev   def5678 msg"} {
		if err := l.Line(state, model.Line{Text: line, Index: i}); err != nil {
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
	want := []lens.Src{lens.LineSrc(0), lens.LineSrc(1)}
	if len(table.Rows) != len(want) || len(table.RowSrc) != len(want) {
		t.Fatalf("rows = %d sources = %d, want %d", len(table.Rows), len(table.RowSrc), len(want))
	}
	for i := range want {
		if table.RowSrc[i] != want[i] {
			t.Fatalf("row %d source = %+v, want %+v", i, table.RowSrc[i], want[i])
		}
	}
}

// git remote draws one row per remote (or per fetch/push URL), so each row
// names the output line it was printed on.
func TestGitRemoteRowsKeepTheirOutputLines(t *testing.T) {
	l := lens.ByID("git.remote")
	state, err := l.Open(model.Cmd{Program: "git", Args: []string{"remote", "-v"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{
		"origin\thttps://example.com/repo.git (fetch)",
		"origin\thttps://example.com/repo.git (push)",
	} {
		if err := l.Line(state, model.Line{Text: line, Index: i}); err != nil {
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
	want := []lens.Src{lens.LineSrc(0), lens.LineSrc(1)}
	if len(table.Rows) != len(want) || len(table.RowSrc) != len(want) {
		t.Fatalf("rows = %d sources = %d, want %d", len(table.Rows), len(table.RowSrc), len(want))
	}
	for i := range want {
		if table.RowSrc[i] != want[i] {
			t.Fatalf("row %d source = %+v, want %+v", i, table.RowSrc[i], want[i])
		}
	}
}
