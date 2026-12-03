package lensview

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
)

// A lens body is rendered inside an Unselectable projection. The filter is an
// input of its own, so it must still take the pointer, the keyboard and narrow
// the rows: the projection is about text selection, not about disabling the
// view's own controls.
func TestListFilterTypesAndNarrowsAfterProjection(t *testing.T) {
	items := make([]lens.Item, 0, 10)
	for i := 0; i < 9; i++ {
		items = append(items, lens.Item{Label: []lens.Span{{Text: fmt.Sprintf("alpha-%d", i)}}})
	}
	items = append(items, lens.Item{Label: []lens.Span{{Text: "beta-item"}}})

	tester := ui.NewTester(func(c *ui.Context) {
		RenderScoped(c, lens.List{Items: items, Filter: true}, "filter-test")
	}, 600, 400)
	tester.Frame()
	tester.Frame()

	row, ok := tester.Find("alpha-0")
	if !ok {
		t.Fatalf("the list's rows are not drawn: %q", tester.Texts())
	}
	// The filter is the 360-wide field directly above the first row. Its
	// placeholder is not a text label, so it is found by that geometry.
	tester.ClickAt(row.X+40, row.Y-8)
	tester.Frame()
	tester.Type("beta")
	tester.Frame()
	tester.Frame()

	if _, ok := tester.Find("beta-item"); !ok {
		t.Fatalf("the row matching the query is gone: %q", tester.Texts())
	}
	if _, ok := tester.Find("alpha-0"); ok {
		t.Fatalf("a row not matching the query is still drawn: %q", tester.Texts())
	}
}
