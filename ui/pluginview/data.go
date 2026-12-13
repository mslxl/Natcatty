package pluginview

// Data-oriented native widgets: the data grid, the graph, the plan graph, and
// the canvas. They are rendered host-side from the same retained tree as the
// core widget set; the guest owns the data and receives events, never drawing
// commands or host pointers.
//
// A data grid may declare a row count far above the rows in one patch. The
// host renders the visible rows through MyGo's virtualizing Table and asks the
// guest for a missing window with item_request, whose Index is the first
// missing display row and Width is how many rows are missing. The guest
// answers with a new patch of row nodes keyed by PropRowIndex, so a large data
// set never crosses the ABI in one batch.

import (
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
	"github.com/mslxl/natcatty/ui/locales"
)

const (
	defaultGraphNodeWidth  = 120
	defaultGraphNodeHeight = 36
	graphColumnGap         = 60
	graphRowGap            = 36
	graphInset             = 12
)

// windowRequest remembers the last visible-window item request of one
// virtualizing surface, so a render only asks the guest when the window
// changes.
type windowRequest struct {
	requested bool
	from      int
	size      int
}

// differs reports whether from and size are a different window than the one
// last requested, and records them as the new window.
func (w *windowRequest) differs(from, size int) bool {
	if w.requested && w.from == from && w.size == size {
		return false
	}
	w.requested, w.from, w.size = true, from, size
	return true
}

// gridCellEdit is the editable cell whose input has the focus. The row is
// absolute: it counts from the grid's first row, not from the page or the
// virtual window.
type gridCellEdit struct {
	row    int
	column int
	text   string
	focus  bool
}

// gridState is the host-owned place, sort, selection, filter, page, layout,
// and edit state of one data grid. It survives tree patches so user choices
// and column widths do not reset whenever the guest re-sends the grid.
type gridState struct {
	list     *ui.ListState
	selected *int
	multi    ui.Selection[int]

	sort    ui.SortOrder
	sortSet bool
	// pluginSort is the last sort fingerprint the guest declared, so a host
	// header click is not mistaken for a plugin patch and vice versa.
	pluginSort string

	mode         domainnativeui.SelectionMode
	modeSet      bool
	selectionSet bool
	selectionFP  string

	filterText     string
	filterDeclared string
	filterSet      bool

	page         int
	pageDeclared int
	pageSet      bool

	layoutSet    bool
	layoutOrder  []string
	layoutWidths map[string]float32
	layoutCols   []string

	edit gridCellEdit

	request windowRequest
}

func (s *Surface) gridState(node *domainnativeui.Node) *gridState {
	state := s.grids[node.ID]
	if state == nil {
		selected := -1
		state = &gridState{
			list:     &ui.ListState{},
			selected: &selected,
			mode:     domainnativeui.SelectionSingle,
			edit:     gridCellEdit{row: -1},
		}
		state.list.Selected = state.selected
		s.grids[node.ID] = state
	}
	return state
}

// dataGrid renders the visible window of a possibly huge row set.
func (s *Surface) dataGrid(c *ui.Context, anchors popupAnchors, tree *domainnativeui.Tree,
	node *domainnativeui.Node) ui.Element {
	state := s.gridState(node)
	disabled := node.BoolProp(domainnativeui.PropDisabled, false)

	mode := domainnativeui.SelectionSingle
	if value, ok := node.Prop(domainnativeui.PropSelectionMode); ok && value.Kind == domainnativeui.PropInt {
		if candidate := domainnativeui.SelectionMode(value.Int); candidate.Valid() {
			mode = candidate
		}
	}
	if !state.modeSet || state.mode != mode {
		state.mode, state.modeSet = mode, true
		state.multi.Clear()
		*state.selected = -1
		state.selectionSet = false
		state.edit = gridCellEdit{row: -1}
	}

	var columns []ui.TableColumn
	var columnIDs []string
	var columnCells []int
	var columnNodes []*domainnativeui.Node
	rowsByIndex := make(map[int]domainnativeui.NodeID)
	rowCount := int(node.IntProp(domainnativeui.PropRowCount, 0))
	highest := -1
	freeze := int(node.IntProp(domainnativeui.PropFreezeColumns, 0))
	cellIndex := -1
	usedIDs := make(map[string]bool)
	for _, childID := range node.Children {
		child, ok := tree.Nodes[childID]
		if !ok || child == nil {
			continue
		}
		switch child.Kind {
		case domainnativeui.NodeDataColumn:
			// Hidden columns keep their cell position in every row, so the
			// position counts before hiding.
			cellIndex++
			if child.BoolProp(domainnativeui.PropHidden, false) {
				continue
			}
			title := child.StringProp(domainnativeui.PropLabel)
			if title == "" {
				title = child.Text
			}
			index := len(columns)
			id := title
			if id == "" {
				id = "column-" + strconv.Itoa(index)
			}
			if usedIDs[id] {
				id += "-" + strconv.Itoa(index)
			}
			usedIDs[id] = true
			columns = append(columns, ui.TableColumn{
				Title:    title,
				ID:       id,
				Width:    float32(child.FloatProp(domainnativeui.PropWidth, 0)),
				Sortable: child.BoolProp(domainnativeui.PropSortable, false),
				Fixed:    index < freeze || child.BoolProp(domainnativeui.PropFrozen, false),
			})
			columnIDs = append(columnIDs, id)
			columnCells = append(columnCells, cellIndex)
			columnNodes = append(columnNodes, child)
		case domainnativeui.NodeDataRow:
			if child.BoolProp(domainnativeui.PropHidden, false) {
				continue
			}
			index := int(child.IntProp(domainnativeui.PropRowIndex, -1))
			if index >= 0 {
				rowsByIndex[index] = childID
				if index > highest {
					highest = index
				}
			}
		}
	}
	if len(columns) == 0 {
		columns = []ui.TableColumn{{Title: "", ID: "column-0"}}
		columnIDs = []string{"column-0"}
		columnCells = []int{0}
		columnNodes = []*domainnativeui.Node{nil}
	}
	if rowCount <= highest {
		rowCount = highest + 1
	}
	if rowCount < 0 {
		rowCount = 0
	}

	// Selection modes map to the shared ListState: single keeps the row
	// cursor, multiple adds a Selection, and range chooses a block of cells.
	state.list.Selected = state.selected
	state.list.Selection = nil
	state.list.CellSelect = false
	switch mode {
	case domainnativeui.SelectionNone:
		state.list.Selected = nil
	case domainnativeui.SelectionMultiple:
		state.list.Selection = &state.multi
	case domainnativeui.SelectionRange:
		state.list.Selection = &state.multi
		state.list.CellSelect = true
		if indexOfString(columnIDs, state.list.Cells.Cursor) < 0 ||
			indexOfString(columnIDs, state.list.Cells.Anchor) < 0 {
			state.list.Cells.Cursor = columnIDs[0]
			state.list.Cells.Anchor = columnIDs[0]
			state.list.Cells.All = false
		}
	}
	if mode != domainnativeui.SelectionNone {
		s.syncListChoice(node, state.list)
	}

	// Paging narrows the table to one page of display rows; row props and
	// cell events keep absolute row indices.
	pageSize := int(node.IntProp(domainnativeui.PropPageSize, 0))
	if pageSize < 0 {
		pageSize = 0
	}
	declaredPage := int(node.IntProp(domainnativeui.PropPageIndex, 0))
	if !state.pageSet || state.pageDeclared != declaredPage {
		state.page, state.pageDeclared, state.pageSet = declaredPage, declaredPage, true
	}
	if state.page < 0 {
		state.page = 0
	}
	pages := 1
	pageOffset := 0
	visibleRows := rowCount
	if pageSize > 0 {
		pages = (rowCount + pageSize - 1) / pageSize
		if pages < 1 {
			pages = 1
		}
		if state.page >= pages {
			state.page = pages - 1
			*state.selected = -1
			state.multi.Clear()
			state.selectionSet = false
		}
		pageOffset = state.page * pageSize
		visibleRows = min(pageSize, max(0, rowCount-pageOffset))
	}

	// A filter field appears when the guest declares one. The host reports
	// each change as find; the guest filters its own rows.
	hasFilter := false
	if value, ok := node.Prop(domainnativeui.PropFilter); ok && value.Kind == domainnativeui.PropString {
		hasFilter = true
		if !state.filterSet || state.filterDeclared != value.Text {
			state.filterText, state.filterDeclared, state.filterSet = value.Text, value.Text, true
		}
	}

	// A sortable grid keeps a live SortOrder so MyGo reports header clicks.
	sortable := false
	for _, column := range columns {
		if column.Sortable {
			sortable = true
			break
		}
	}
	if sortable {
		column := int(node.IntProp(domainnativeui.PropSortColumn, -1))
		descending := node.BoolProp(domainnativeui.PropSortDescending, false)
		fingerprint := strconv.Itoa(column) + ":" + strconv.FormatBool(descending)
		if !state.sortSet || state.pluginSort != fingerprint {
			state.sortSet = true
			state.pluginSort = fingerprint
			state.sort = ui.SortOrder{Descending: descending}
			if column >= 0 && column < len(columnIDs) {
				state.sort.Column = columnIDs[column]
			}
		}
		state.list.Sort = &state.sort
	}

	if !disabled {
		// Copy and paste act on one cell. The host owns the clipboard and
		// tells the guest which cell it acted on so the guest can update its
		// own data.
		state.list.CellMenu = func(menu *ui.Menu, row, column int) {
			s.gridCellMenu(c, menu, tree, node, state, pageSize, row, column,
				rowsByIndex, columnCells)
		}
	} else {
		state.list.CellMenu = nil
	}

	before := state.sort
	firstMissing, missingCount := -1, 0
	width := float32(node.FloatProp(domainnativeui.PropWidth, 0))
	height := float32(node.FloatProp(domainnativeui.PropHeight, 0))
	wrapped := hasFilter || pageSize > 0
	buildTable := func() ui.Element {
		table := ui.Table(c, state.list, columns, visibleRows, func(row, column int) {
			if column < 0 || column >= len(columnCells) {
				return
			}
			actual := pageOffset + row
			rowID, ok := rowsByIndex[actual]
			if !ok {
				if column == 0 {
					if firstMissing < 0 {
						firstMissing = actual
					}
					missingCount++
				}
				return
			}
			rowNode, ok := tree.Nodes[rowID]
			if !ok || rowNode == nil {
				return
			}
			cell := columnCells[column]
			if cell < 0 || cell >= len(rowNode.Children) {
				return
			}
			cellID := rowNode.Children[cell]
			if state.edit.row == actual && state.edit.column == column {
				s.gridEditInput(c, tree, node, state, cellID,
					gridCellInvalid(tree, cellID, columnNodes[column], rowNode))
				return
			}
			element := s.dataGridCell(c, anchors, tree, cellID)
			if gridCellInvalid(tree, cellID, columnNodes[column], rowNode) {
				element = element.TextColor(c.Theme().Danger)
			}
		})
		if width > 0 {
			table = table.Width(width)
		}
		if wrapped {
			table = table.Grow(1)
		} else if height > 0 {
			table = table.Height(height)
		}
		if disabled {
			table = table.Disabled(true)
		}
		return table
	}

	var table ui.Element
	var element ui.Element
	if !wrapped {
		table = buildTable()
		element = table
	} else {
		wantFocus := s.pendingFocus == node.ID
		// The filter and paging controls need a column around the table. A
		// host focus request must land on the table itself, or the arrows and
		// typing would go to the column instead of the rows.
		element = ui.Column(c).Gap(4).Children(func() {
			if hasFilter {
				field := ui.SearchField(c, &state.filterText)
				if label := accessibleLabel(tree, node); label != "" {
					field = field.Label(label)
				}
				if field.Changed() {
					s.emit(node.ID, domainnativeui.Event{
						Kind: domainnativeui.EventFind, Text: state.filterText,
					})
				}
			}
			table = buildTable()
			if wantFocus {
				table = table.Focus()
				s.pendingFocus = 0
			}
			if pageSize > 0 {
				s.gridPaging(c, node, state, pageSize, pages, disabled)
			}
		})
	}

	// A header click changes the sort order and makes MyGo report Changed,
	// but it does not select a row. Emit selection only when the chosen rows
	// or the chosen cell block actually changed, so sorting never fabricates
	// a selection.
	if mode != domainnativeui.SelectionNone {
		selected := -1
		if state.selected != nil {
			selected = *state.selected
		}
		fingerprint := strconv.Itoa(selected) + ":" + strconv.Itoa(state.multi.Len())
		if mode == domainnativeui.SelectionRange {
			fingerprint += ":" + state.list.Cells.Cursor + ":" +
				state.list.Cells.Anchor + ":" + strconv.FormatBool(state.list.Cells.All)
		}
		switch {
		case !state.selectionSet:
			state.selectionSet = true
			state.selectionFP = fingerprint
		case fingerprint != state.selectionFP:
			if table.Changed() {
				if state.edit.row >= 0 {
					s.finishGridEdit(node, state, false)
				}
				s.emitGridSelection(node, tree, state, mode, pageOffset, columnIDs)
			}
			state.selectionFP = fingerprint
		}
	}
	if table.Submitted() && mode != domainnativeui.SelectionNone && state.selected != nil {
		row := pageOffset + *state.selected
		s.emit(node.ID, domainnativeui.Event{
			Kind: domainnativeui.EventSubmit, Index: int32(row), Y: float32(row),
		})
		s.beginGridEdit(tree, node, state, row, mode, columnIDs, columnNodes, columnCells, rowsByIndex)
	}
	if sortable && (state.sort != before) {
		index := indexOfString(columnIDs, state.sort.Column)
		direction := "asc"
		if state.sort.Descending {
			direction = "desc"
		}
		s.emit(node.ID, domainnativeui.Event{
			Kind: domainnativeui.EventChange, Index: int32(index), Text: direction,
		})
	}
	s.gridLayoutEvents(node, state, columnIDs, columnNodes)

	// Ask for the first missing visible window. The request is coalesced by
	// the event queue and only re-sent when the window changes, so scrolling a
	// huge grid cannot flood the guest.
	if firstMissing >= 0 {
		if state.request.differs(firstMissing, missingCount) {
			s.emit(node.ID, domainnativeui.Event{
				Kind:  domainnativeui.EventItemRequest,
				Index: int32(firstMissing),
				Width: float32(missingCount),
			})
		}
	} else {
		state.request.requested = false
	}

	// renderNode wraps the surface with the shared input binding, which
	// reports the wheel on this data_grid node; the table scrolls its virtual
	// window itself.
	return element
}

// gridEditInput draws the input of one editable cell. Enter commits the text
// and Escape cancels it; both tell the guest which cell and text the user
// acted on, and the guest validates or patches its own data.
func (s *Surface) gridEditInput(c *ui.Context, tree *domainnativeui.Tree,
	grid *domainnativeui.Node, state *gridState, cellID domainnativeui.NodeID,
	invalid bool) {
	nc := c.Key(nodeKey{id: cellID})
	input := ui.TextInputBase(nc, &state.edit.text)
	if cell, ok := tree.Nodes[cellID]; ok && cell != nil {
		label := cell.StringProp(domainnativeui.PropLabel)
		if label == "" {
			label = cell.Text
		}
		if label != "" {
			input = input.Label(label)
		}
	}
	if invalid {
		input = input.BorderWidth(1).BorderColor(c.Theme().Danger)
	}
	if !state.edit.focus {
		input = input.Focus()
		state.edit.focus = true
	}
	input.OnTextKey(func(k ui.TextKey) bool {
		switch {
		case k.Key == ui.KeyEnter && k.Mods == 0:
			state.edit.text = k.Text()
			s.finishGridEdit(grid, state, true)
			return true
		case k.Key == ui.KeyEscape && k.Mods == 0:
			s.finishGridEdit(grid, state, false)
			return true
		}
		return false
	})
}

// beginGridEdit starts editing the chosen row, preferring the chosen cell
// column in range mode and otherwise the first editable column.
func (s *Surface) beginGridEdit(tree *domainnativeui.Tree, grid *domainnativeui.Node,
	state *gridState, row int, mode domainnativeui.SelectionMode,
	columnIDs []string, columnNodes []*domainnativeui.Node, columnCells []int,
	rowsByIndex map[int]domainnativeui.NodeID) {
	if state.edit.row >= 0 || row < 0 {
		return
	}
	rowNode, ok := tree.Nodes[rowsByIndex[row]]
	if !ok || rowNode == nil {
		return
	}
	preferred := -1
	if mode == domainnativeui.SelectionRange {
		preferred = indexOfString(columnIDs, state.list.Cells.Cursor)
	}
	editable := func(column int) bool {
		return column >= 0 && column < len(columnNodes) &&
			columnCells[column] >= 0 && columnCells[column] < len(rowNode.Children) &&
			gridCellEditable(grid, columnNodes[column], rowNode)
	}
	if !editable(preferred) {
		preferred = -1
		for column := range columnNodes {
			if editable(column) {
				preferred = column
				break
			}
		}
	}
	if preferred < 0 {
		return
	}
	state.edit = gridCellEdit{
		row:    row,
		column: preferred,
		text:   gridCellText(tree, rowNode.Children[columnCells[preferred]]),
	}
}

// finishGridEdit ends the current edit, reporting commit or cancel with the
// edited cell.
func (s *Surface) finishGridEdit(grid *domainnativeui.Node, state *gridState, commit bool) {
	if state.edit.row < 0 {
		return
	}
	event := domainnativeui.Event{
		Kind:  domainnativeui.EventCancel,
		Index: int32(state.edit.column),
		X:     float32(state.edit.column),
		Y:     float32(state.edit.row),
	}
	if commit {
		event.Kind = domainnativeui.EventCommit
		event.Text = state.edit.text
	}
	state.edit = gridCellEdit{row: -1}
	s.emit(grid.ID, event)
}

// gridCellMenu builds the cell context menu: copy the cell's text, or paste
// the clipboard into it. The guest receives the cell and text and updates its
// own row data.
func (s *Surface) gridCellMenu(c *ui.Context, menu *ui.Menu, tree *domainnativeui.Tree,
	grid *domainnativeui.Node, state *gridState, pageSize, row, column int,
	rowsByIndex map[int]domainnativeui.NodeID, columnCells []int) {
	if row < 0 || column < 0 || column >= len(columnCells) {
		return
	}
	actual := pageSize*state.page + row
	text := ""
	if rowID, ok := rowsByIndex[actual]; ok {
		if rowNode, ok := tree.Nodes[rowID]; ok && rowNode != nil {
			cell := columnCells[column]
			if cell >= 0 && cell < len(rowNode.Children) {
				text = gridCellText(tree, rowNode.Children[cell])
			}
		}
	}
	copyItem := menu.Item(locales.SessionMenuCopy()).Disabled(text == "")
	if copyItem.Chosen() {
		c.WriteClipboard(text)
		s.emit(grid.ID, domainnativeui.Event{
			Kind: domainnativeui.EventCopy, X: float32(column), Y: float32(actual), Text: text,
		})
	}
	menu.Separator()
	if menu.Item(locales.SessionMenuPaste()).Chosen() {
		text := c.ReadClipboard()
		if len(text) > domainnativeui.MaxTextBytes {
			text = text[:chunkBoundary(text, domainnativeui.MaxTextBytes)]
		}
		if text != "" {
			s.emit(grid.ID, domainnativeui.Event{
				Kind: domainnativeui.EventPaste, X: float32(column), Y: float32(actual), Text: text,
			})
		}
	}
}

// gridPaging draws the previous/next controls and the page counter. A click
// moves the host page immediately and reports it; the guest patches its rows
// for the new page.
func (s *Surface) gridPaging(c *ui.Context, grid *domainnativeui.Node,
	state *gridState, pageSize, pages int, disabled bool) {
	row := ui.Row(c).Gap(6).AlignItems(ui.Center)
	row.Children(func() {
		previous := ui.ButtonBase(c).Role(ui.RoleButton).Label("‹").
			Disabled(disabled || state.page <= 0).
			Children(func() {
				ui.Text(c, "‹").FontSize(12)
			})
		if previous.Clicked() && !disabled && state.page > 0 {
			s.setGridPage(grid, state, state.page-1)
		}
		ui.Text(c, strconv.Itoa(state.page+1)+"/"+strconv.Itoa(pages)).FontSize(12)
		next := ui.ButtonBase(c).Role(ui.RoleButton).Label("›").
			Disabled(disabled || state.page+1 >= pages).
			Children(func() {
				ui.Text(c, "›").FontSize(12)
			})
		if next.Clicked() && !disabled && state.page+1 < pages {
			s.setGridPage(grid, state, state.page+1)
		}
	})
}

// setGridPage moves the host page and clears the row and cell choice, which
// only names rows of the page that was shown.
func (s *Surface) setGridPage(grid *domainnativeui.Node, state *gridState, page int) {
	if state.edit.row >= 0 {
		s.finishGridEdit(grid, state, false)
	}
	state.page = page
	*state.selected = -1
	state.multi.Clear()
	state.selectionSet = false
	s.emit(grid.ID, domainnativeui.Event{
		Kind: domainnativeui.EventChange, Index: int32(page), Text: "page",
	})
}

// emitGridSelection reports the chosen rows, with the columns of a range
// block and the absolute rows they span.
func (s *Surface) emitGridSelection(node *domainnativeui.Node, tree *domainnativeui.Tree,
	state *gridState, mode domainnativeui.SelectionMode, pageOffset int, columnIDs []string) {
	selected := -1
	if state.selected != nil {
		selected = *state.selected
	}
	event := domainnativeui.Event{Kind: domainnativeui.EventSelection, Index: -1}
	if selected >= 0 {
		event.Index = int32(pageOffset + selected)
		event.Y = float32(pageOffset + selected)
	}
	if mode == domainnativeui.SelectionRange {
		if left, right, ok := gridColumnBlock(columnIDs, state.list.Cells); ok {
			event.X = float32(left)
			event.Width = float32(right - left + 1)
		}
		minRow, maxRow := selected, selected
		any := selected >= 0
		for row := range state.multi.All() {
			if !any || row < minRow {
				minRow = row
			}
			if !any || row > maxRow {
				maxRow = row
			}
			any = true
		}
		if any {
			event.Y = float32(pageOffset + minRow)
			event.Height = float32(maxRow - minRow + 1)
		}
	}
	s.emit(node.ID, event)
}

// gridColumnBlock returns the visible column indices of a chosen cell block.
func gridColumnBlock(columnIDs []string, cells ui.ColumnRange) (int, int, bool) {
	if len(columnIDs) == 0 {
		return 0, 0, false
	}
	if cells.All {
		return 0, len(columnIDs) - 1, true
	}
	left := indexOfString(columnIDs, cells.Anchor)
	right := indexOfString(columnIDs, cells.Cursor)
	if left < 0 || right < 0 {
		return 0, 0, false
	}
	if left > right {
		left, right = right, left
	}
	return left, right, true
}

// gridLayoutEvents reports user column reordering and resizing. The guest
// receives the new place or width and can persist its own layout; the host
// keeps ListState.Columns so the layout survives tree patches.
func (s *Surface) gridLayoutEvents(node *domainnativeui.Node, state *gridState,
	columnIDs []string, columnNodes []*domainnativeui.Node) {
	layout := state.list.Columns
	if !state.layoutSet || !sameStringSet(columnIDs, state.layoutCols) {
		state.layoutSet = true
		state.layoutCols = append(state.layoutCols[:0], columnIDs...)
		state.layoutOrder = append(state.layoutOrder[:0], gridLayoutOrder(layout.Order, columnIDs)...)
		state.layoutWidths = copyWidths(layout.Widths)
		return
	}
	order := gridLayoutOrder(layout.Order, columnIDs)
	if !equalStrings(order, state.layoutOrder) {
		for index, id := range order {
			previous := indexOfString(state.layoutOrder, id)
			if previous < 0 || previous == index {
				continue
			}
			event := domainnativeui.Event{
				Kind: domainnativeui.EventReorder, Index: int32(previous),
				Width: float32(index), Text: id,
			}
			if column := indexOfString(columnIDs, id); column >= 0 && columnNodes[column] != nil {
				event.Related = domainnativeui.IDFromNode(columnNodes[column].ID)
			}
			s.emit(node.ID, event)
			break
		}
	}
	for _, id := range columnIDs {
		width, ok := layout.Widths[id]
		if !ok {
			continue
		}
		previous, had := state.layoutWidths[id]
		if had && previous == width {
			continue
		}
		column := indexOfString(columnIDs, id)
		event := domainnativeui.Event{
			Kind: domainnativeui.EventResize, Index: int32(column),
			Width: width, Text: id,
		}
		if column >= 0 && columnNodes[column] != nil {
			event.Related = domainnativeui.IDFromNode(columnNodes[column].ID)
		}
		s.emit(node.ID, event)
	}
	state.layoutOrder = append(state.layoutOrder[:0], order...)
	state.layoutWidths = copyWidths(layout.Widths)
}

func gridLayoutOrder(order, columnIDs []string) []string {
	if len(order) > 0 {
		return order
	}
	return columnIDs
}

func copyWidths(widths map[string]float32) map[string]float32 {
	if widths == nil {
		return nil
	}
	copied := make(map[string]float32, len(widths))
	for id, width := range widths {
		copied[id] = width
	}
	return copied
}

func indexOfString(values []string, value string) int {
	for i, candidate := range values {
		if candidate == value {
			return i
		}
	}
	return -1
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, value := range a {
		if indexOfString(b, value) < 0 {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// gridCellEditable reports whether a cell may be edited. An explicit false on
// the grid, column, or row wins; an explicit true on any of them enables the
// cell.
func gridCellEditable(grid, column, row *domainnativeui.Node) bool {
	nodes := []*domainnativeui.Node{grid, column, row}
	for _, node := range nodes {
		if node == nil {
			continue
		}
		if value, ok := node.Prop(domainnativeui.PropEditable); ok &&
			value.Kind == domainnativeui.PropBool && value.Int == 0 {
			return false
		}
	}
	for _, node := range nodes {
		if node != nil && node.BoolProp(domainnativeui.PropEditable, false) {
			return true
		}
	}
	return false
}

// gridCellInvalid reports whether the guest marked the cell, its column, or its
// row as failing validation.
func gridCellInvalid(tree *domainnativeui.Tree, cell domainnativeui.NodeID, column, row *domainnativeui.Node) bool {
	if cellNode, ok := tree.Node(cell); ok && cellNode.BoolProp(domainnativeui.PropInvalid, false) {
		return true
	}
	return (column != nil && column.BoolProp(domainnativeui.PropInvalid, false)) ||
		(row != nil && row.BoolProp(domainnativeui.PropInvalid, false))
}

// gridCellText returns the text an editor starts with.
func gridCellText(tree *domainnativeui.Tree, id domainnativeui.NodeID) string {
	cell, ok := tree.Nodes[id]
	if !ok || cell == nil {
		return ""
	}
	if cell.Text != "" {
		return cell.Text
	}
	return cell.StringProp(domainnativeui.PropLabel)
}

// dataGridCell draws one cell without input bindings. MyGo routes a wheel to
// the innermost element that has a handler, so cells stay inert and the
// grid's own scroll handler receives the gesture and attributes it to the
// data_grid node.
func (s *Surface) dataGridCell(c *ui.Context, anchors popupAnchors, tree *domainnativeui.Tree,
	id domainnativeui.NodeID) ui.Element {
	cell, ok := tree.Nodes[id]
	if !ok || cell == nil || cell.BoolProp(domainnativeui.PropHidden, false) {
		return ui.Element{}
	}
	nc := c.Key(nodeKey{id: id})
	switch cell.Kind {
	case domainnativeui.NodeText:
		return ui.Text(nc, cell.Text)
	case domainnativeui.NodeBadge:
		return ui.Badge(nc, cell.Text)
	case domainnativeui.NodeProgress:
		return s.progress(nc, cell)
	case domainnativeui.NodeImage:
		return s.image(nc, tree, cell)
	default:
		return s.renderNode(c, anchors, tree, id)
	}
}

// graphBox is one laid-out graph node in graph-local DIPs.
type graphBox struct {
	id       domainnativeui.NodeID
	index    int
	x, y     float32
	w, h     float32
	label    string
	hasX     bool
	hasY     bool
	selected bool
	disabled bool
}

type graphEdge struct {
	from, to domainnativeui.NodeID
	directed bool
	width    float32
	stroke   domainnativeui.Token
}

// graph renders nodes and edges with a host-side layout. Explicit x/y props
// win; otherwise LayoutRow, LayoutColumn, and LayoutGrid/Box choose a
// deterministic automatic layout, so the guest may send either.
func (s *Surface) graph(c *ui.Context, tree *domainnativeui.Tree,
	node *domainnativeui.Node) ui.Element {
	var boxes []graphBox
	var edges []graphEdge
	index := 0
	for _, childID := range node.Children {
		child, ok := tree.Nodes[childID]
		if !ok || child == nil || child.BoolProp(domainnativeui.PropHidden, false) {
			continue
		}
		switch child.Kind {
		case domainnativeui.NodeGraphNode:
			label := child.StringProp(domainnativeui.PropLabel)
			if label == "" {
				label = child.Text
			}
			xValue, hasX := child.Prop(domainnativeui.PropX)
			yValue, hasY := child.Prop(domainnativeui.PropY)
			box := graphBox{
				id:       childID,
				index:    index,
				w:        float32(child.FloatProp(domainnativeui.PropWidth, defaultGraphNodeWidth)),
				h:        float32(child.FloatProp(domainnativeui.PropHeight, defaultGraphNodeHeight)),
				label:    label,
				hasX:     hasX && xValue.Kind == domainnativeui.PropFloat,
				hasY:     hasY && yValue.Kind == domainnativeui.PropFloat,
				selected: child.IntProp(domainnativeui.PropSelected, 0) != 0,
				disabled: child.BoolProp(domainnativeui.PropDisabled, false),
			}
			if box.hasX {
				box.x = float32(xValue.Float)
			}
			if box.hasY {
				box.y = float32(yValue.Float)
			}
			boxes = append(boxes, box)
			index++
		case domainnativeui.NodeGraphEdge:
			from, okFrom := refNodeID(child, domainnativeui.PropFrom)
			to, okTo := refNodeID(child, domainnativeui.PropTo)
			if !okFrom || !okTo {
				continue
			}
			stroke := domainnativeui.TokenBorder
			if value, ok := child.Prop(domainnativeui.PropStrokeToken); ok && value.Kind == domainnativeui.PropInt {
				stroke = domainnativeui.Token(value.Int)
			}
			edges = append(edges, graphEdge{
				from:     from,
				to:       to,
				directed: child.BoolProp(domainnativeui.PropDirected, false),
				width:    float32(child.FloatProp(domainnativeui.PropLineWidth, 1)),
				stroke:   stroke,
			})
		}
	}

	autoLayoutGraph(boxes, domainnativeui.Layout(node.IntProp(domainnativeui.PropLayout, int64(domainnativeui.LayoutGrid))))

	width := float32(node.FloatProp(domainnativeui.PropWidth, 0))
	height := float32(node.FloatProp(domainnativeui.PropHeight, 0))
	extentW, extentH := graphExtent(boxes)
	if width < extentW {
		width = extentW
	}
	if height < extentH {
		height = extentH
	}
	if width <= 0 {
		width = graphInset * 2
	}
	if height <= 0 {
		height = graphInset * 2
	}

	byID := make(map[domainnativeui.NodeID]int, len(boxes))
	for i, box := range boxes {
		byID[box.id] = i
	}
	element := ui.Box(c).Width(width).Height(height)
	element = element.Draw(func(p *ui.Painter, r ui.Rect) {
		for _, edge := range edges {
			fromIndex, okFrom := byID[edge.from]
			toIndex, okTo := byID[edge.to]
			if !okFrom || !okTo {
				continue
			}
			from := centered(boxes[fromIndex])
			to := centered(boxes[toIndex])
			p.Line(from.x, from.y, to.x, to.y, edge.width, tokenColor(c, edge.stroke))
			if edge.directed {
				drawArrow(p, from, to, edge.width, tokenColor(c, edge.stroke))
			}
		}
	})
	element = element.Children(func() {
		for _, box := range boxes {
			s.graphNode(c, node, box)
		}
	})
	return element
}

// graphNode draws one node as a labeled box and reports its interaction on the
// graph node, with the pressed node as Related.
func (s *Surface) graphNode(c *ui.Context, graph *domainnativeui.Node, box graphBox) {
	background := domainnativeui.TokenSurface
	text := domainnativeui.TokenText
	if box.selected {
		background = domainnativeui.TokenAccent
		text = domainnativeui.TokenAccentText
	}
	if box.disabled {
		text = domainnativeui.TokenTextMuted
	}
	element := ui.Text(c, box.label).Absolute().
		Left(box.x).Top(box.y).Width(box.w).Height(box.h).Padding(8).
		FontSize(13).TextColor(tokenColor(c, text))
	element = element.Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, tokenColor(c, background), 6)
		p.Stroke(r, tokenColor(c, domainnativeui.TokenBorder), 6, 1)
	})
	if box.disabled {
		return
	}
	if element.Clicked() {
		s.emit(graph.ID, domainnativeui.Event{
			Kind: domainnativeui.EventSelection, Index: int32(box.index),
			Text: box.label, Related: domainnativeui.IDFromNode(box.id),
		})
	}
	if element.DoubleClicked() {
		s.emit(graph.ID, domainnativeui.Event{
			Kind: domainnativeui.EventDoubleClick, Index: int32(box.index),
			Text: box.label, Related: domainnativeui.IDFromNode(box.id),
		})
	}
	if element.RightClicked() {
		s.emit(graph.ID, domainnativeui.Event{
			Kind: domainnativeui.EventContextMenu, Index: int32(box.index),
			Text: box.label, Related: domainnativeui.IDFromNode(box.id),
		})
	}
}

type point struct{ x, y float32 }

func centered(box graphBox) point {
	return point{x: box.x + box.w/2, y: box.y + box.h/2}
}

func drawArrow(p *ui.Painter, from, to point, width float32, color ui.Color) {
	angle := math.Atan2(float64(to.y-from.y), float64(to.x-from.x))
	const size = 10.0
	for _, offset := range []float64{2.6, -2.6} {
		x := to.x - float32(size*math.Cos(angle+offset))
		y := to.y - float32(size*math.Sin(angle+offset))
		p.Line(to.x, to.y, x, y, width, color)
	}
}

// autoLayoutGraph fills the coordinates the guest did not give. Row and
// Column lay the nodes in one line; Grid and Box wrap them into a square.
func autoLayoutGraph(boxes []graphBox, layout domainnativeui.Layout) {
	if len(boxes) == 0 {
		return
	}
	maxW, maxH := float32(0), float32(0)
	for _, box := range boxes {
		if box.w > maxW {
			maxW = box.w
		}
		if box.h > maxH {
			maxH = box.h
		}
	}
	stepX := maxW + graphColumnGap
	stepY := maxH + graphRowGap
	columns := 1
	switch layout {
	case domainnativeui.LayoutRow:
		columns = len(boxes)
	case domainnativeui.LayoutColumn:
		stepX = 0
	default:
		columns = int(math.Ceil(math.Sqrt(float64(len(boxes)))))
		if columns < 1 {
			columns = 1
		}
	}
	for i := range boxes {
		box := &boxes[i]
		if !box.hasX {
			if stepX == 0 {
				box.x = graphInset
			} else {
				box.x = graphInset + float32(i%columns)*stepX
			}
		}
		if !box.hasY {
			if stepX == 0 { // LayoutColumn: one per row
				box.y = graphInset + float32(i)*stepY
			} else {
				box.y = graphInset + float32(i/columns)*stepY
			}
		}
	}
}

func graphExtent(boxes []graphBox) (float32, float32) {
	width, height := float32(0), float32(0)
	for _, box := range boxes {
		if right := box.x + box.w + graphInset; right > width {
			width = right
		}
		if bottom := box.y + box.h + graphInset; bottom > height {
			height = bottom
		}
	}
	return width, height
}

// refNodeID resolves a stored node-reference prop to a live guest id.
func refNodeID(node *domainnativeui.Node, prop domainnativeui.PropID) (domainnativeui.NodeID, bool) {
	value, ok := node.Prop(prop)
	if !ok || value.Kind != domainnativeui.PropRef {
		return 0, false
	}
	return value.Ref.NodeID()
}

// planGraph renders a plan tree as indented rows with status, cost, and
// annotations. Its interaction is contained: every event is queued for the
// plan_graph node, and a plan node's handle is never sent to the surrounding
// container.
func (s *Surface) planGraph(c *ui.Context, tree *domainnativeui.Tree,
	node *domainnativeui.Node) ui.Element {
	disabled := node.BoolProp(domainnativeui.PropDisabled, false)
	element := ui.Column(c).Gap(2)
	element = element.Children(func() {
		index := 0
		var walk func(id domainnativeui.NodeID, depth int, visible bool)
		walk = func(id domainnativeui.NodeID, depth int, visible bool) {
			plan, ok := tree.Nodes[id]
			if !ok || plan == nil || !visible || plan.BoolProp(domainnativeui.PropHidden, false) {
				return
			}
			label := plan.Text
			if label == "" {
				label = plan.StringProp(domainnativeui.PropLabel)
			}
			expandedPtr := s.syncedBool(plan, plan.BoolProp(domainnativeui.PropExpanded, false))
			wasExpanded := *expandedPtr
			line := strings.Repeat("  ", depth) + planStatusPrefix(plan.IntProp(domainnativeui.PropPlanStatus, 0)) + label
			if cost := plan.FloatProp(domainnativeui.PropCost, 0); cost > 0 {
				line += "  " + strconv.FormatFloat(cost, 'g', -1, 64)
			}
			if annotation := plan.StringProp(domainnativeui.PropAnnotation); annotation != "" {
				line += " — " + annotation
			}
			rowIndex := index
			index++
			row := ui.Row(c).Padding(2).Label(label).Children(func() {
				ui.Text(c, line)
			})
			if !disabled && row.Clicked() {
				s.emit(node.ID, domainnativeui.Event{
					Kind: domainnativeui.EventSelection, Index: int32(rowIndex),
					Text: label, Related: domainnativeui.IDFromNode(plan.ID),
				})
			}
			if !disabled && row.DoubleClicked() {
				*expandedPtr = !*expandedPtr
				s.emit(node.ID, domainnativeui.Event{
					Kind: domainnativeui.EventSubmit, Index: int32(rowIndex),
					Text: label, Related: domainnativeui.IDFromNode(plan.ID),
				})
			}
			if !disabled && row.RightClicked() {
				s.emit(node.ID, domainnativeui.Event{
					Kind: domainnativeui.EventContextMenu, Index: int32(rowIndex),
					Text: label, Related: domainnativeui.IDFromNode(plan.ID),
				})
			}
			children := append([]domainnativeui.NodeID(nil), plan.Children...)
			for _, child := range children {
				walk(child, depth+1, *expandedPtr || wasExpanded)
			}
		}
		for _, child := range node.Children {
			walk(child, 0, true)
		}
	})
	return element
}

// planStatusPrefix marks a plan node with locale-neutral punctuation rather
// than host-authored words, so the host adds no untranslated display text.
func planStatusPrefix(status int64) string {
	switch domainnativeui.PlanStatus(status) {
	case domainnativeui.PlanRunning:
		return "> "
	case domainnativeui.PlanDone:
		return "= "
	case domainnativeui.PlanFailed:
		return "! "
	case domainnativeui.PlanSkipped:
		return "- "
	}
	return ""
}

// canvas draws its primitives and hosted images and reports pointer input in
// canvas-local DIPs: the host subtracts the canvas's own origin, never a
// window coordinate or a guest-provided transform.
func (s *Surface) canvas(c *ui.Context, tree *domainnativeui.Tree,
	node *domainnativeui.Node) ui.Element {
	width := float32(node.FloatProp(domainnativeui.PropWidth, 0))
	height := float32(node.FloatProp(domainnativeui.PropHeight, 0))

	var textShapes []domainnativeui.NodeID
	for _, childID := range node.Children {
		child, ok := tree.Nodes[childID]
		if !ok || child == nil || child.BoolProp(domainnativeui.PropHidden, false) {
			continue
		}
		if child.Kind == domainnativeui.NodeCanvasShape &&
			domainnativeui.CanvasShape(child.IntProp(domainnativeui.PropShape, -1)) == domainnativeui.CanvasText {
			textShapes = append(textShapes, childID)
		}
	}

	element := ui.Box(c).Width(width).Height(height)
	element = element.Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, tokenColor(c, domainnativeui.TokenSurface), 4)
		for _, childID := range node.Children {
			shape, ok := tree.Nodes[childID]
			if !ok || shape == nil || shape.BoolProp(domainnativeui.PropHidden, false) {
				continue
			}
			if shape.Kind != domainnativeui.NodeCanvasShape {
				continue
			}
			s.drawCanvasShape(c, p, shape, r)
		}
	})
	element = element.Children(func() {
		for _, childID := range textShapes {
			shape, ok := tree.Nodes[childID]
			if !ok || shape == nil {
				continue
			}
			text := shape.Text
			if text == "" {
				text = shape.StringProp(domainnativeui.PropLabel)
			}
			size := float32(shape.FloatProp(domainnativeui.PropFontSize, 13))
			ui.Text(c, text).Absolute().
				Left(float32(shape.FloatProp(domainnativeui.PropX, 0))).
				Top(float32(shape.FloatProp(domainnativeui.PropY, 0))).
				FontSize(size).
				TextColor(tokenColor(c, canvasStroke(shape, domainnativeui.TokenText)))
		}
	})

	// A click, double click, context menu, or drag over the canvas reports
	// the pointer relative to the canvas's top-left corner.
	if disabled := node.BoolProp(domainnativeui.PropDisabled, false); disabled {
		return element
	}
	if x, y, over := element.PointerPosition(); over {
		if element.Clicked() {
			s.emit(node.ID, domainnativeui.Event{Kind: domainnativeui.EventClick, X: x, Y: y})
		}
		if element.DoubleClicked() {
			s.emit(node.ID, domainnativeui.Event{Kind: domainnativeui.EventDoubleClick, X: x, Y: y})
		}
		if element.RightClicked() {
			s.emit(node.ID, domainnativeui.Event{Kind: domainnativeui.EventContextMenu, X: x, Y: y, Button: 1})
		}
		if dx, dy, dragged := element.Dragged(); dragged && (dx != 0 || dy != 0) {
			s.emit(node.ID, domainnativeui.Event{
				Kind: domainnativeui.EventDrag, X: x, Y: y, DX: dx, DY: dy,
			})
		}
	}
	return element
}

// drawCanvasShape paints one primitive in canvas-local DIPs. The painter
// draws in window coordinates, so the canvas box's origin is added here.
func (s *Surface) drawCanvasShape(c *ui.Context, p *ui.Painter, shape *domainnativeui.Node,
	origin ui.Rect) {
	x := origin.X + float32(shape.FloatProp(domainnativeui.PropX, 0))
	y := origin.Y + float32(shape.FloatProp(domainnativeui.PropY, 0))
	w := float32(shape.FloatProp(domainnativeui.PropWidth, 0))
	h := float32(shape.FloatProp(domainnativeui.PropHeight, 0))
	rect := ui.Rect{X: x, Y: y, W: w, H: h}
	fill := canvasFill(shape)
	stroke := canvasStroke(shape, domainnativeui.TokenBorder)
	lineWidth := float32(shape.FloatProp(domainnativeui.PropLineWidth, 1))
	if lineWidth <= 0 {
		lineWidth = 1
	}
	switch domainnativeui.CanvasShape(shape.IntProp(domainnativeui.PropShape, int64(domainnativeui.CanvasRect))) {
	case domainnativeui.CanvasRect:
		p.Fill(rect, tokenColor(c, fill), 0)
		if _, ok := shape.Prop(domainnativeui.PropStrokeToken); ok {
			p.Stroke(rect, tokenColor(c, stroke), 0, lineWidth)
		}
	case domainnativeui.CanvasEllipse:
		radius := min(w, h) / 2
		p.Fill(rect, tokenColor(c, fill), radius)
		if _, ok := shape.Prop(domainnativeui.PropStrokeToken); ok {
			p.Stroke(rect, tokenColor(c, stroke), radius, lineWidth)
		}
	case domainnativeui.CanvasLine:
		p.Line(x, y, x+w, y+h, lineWidth, tokenColor(c, stroke))
	case domainnativeui.CanvasImage:
		if s.options.Assets != nil {
			if source, ok := s.options.Assets(shape.StringProp(domainnativeui.PropSrc)); ok {
				p.Image(source, rect, ui.FillBox)
				return
			}
		}
		// An unresolved packaged asset stays a bounded placeholder; the ABI
		// never loads a remote URL.
		if w > 0 && h > 0 {
			p.Stroke(rect, tokenColor(c, domainnativeui.TokenBorder), 2, 1)
		}
	}
}

func canvasFill(shape *domainnativeui.Node) domainnativeui.Token {
	if value, ok := shape.Prop(domainnativeui.PropFillToken); ok && value.Kind == domainnativeui.PropInt {
		return domainnativeui.Token(value.Int)
	}
	return domainnativeui.TokenSurface
}

func canvasStroke(shape *domainnativeui.Node, def domainnativeui.Token) domainnativeui.Token {
	if value, ok := shape.Prop(domainnativeui.PropStrokeToken); ok && value.Kind == domainnativeui.PropInt {
		return domainnativeui.Token(value.Int)
	}
	if value, ok := shape.Prop(domainnativeui.PropTextToken); ok && value.Kind == domainnativeui.PropInt {
		return domainnativeui.Token(value.Int)
	}
	return def
}
