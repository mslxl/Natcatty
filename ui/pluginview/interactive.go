package pluginview

// Interactive widgets: the code editor, rich tabs, popups, the split layout,
// and the status row. Like the core widget set they are drawn host-side from
// the retained tree; the guest owns the text, decorations, items, and the
// tab, menu, and layout data, and receives events for every user action.
//
// The code editor's text is larger than one node's ordinary text: it lives
// in the session's per-node editor buffer, which the renderer reads and
// writes back in bounded chunks. The MyGo editor keeps its own undo
// history and selection; only a plugin-side text change resets it.

import (
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
	"github.com/mslxl/natcatty/ui/locales"
)

// EditorSession is the optional session port of the code editor. It returns
// the host-owned buffer of one code_editor node, allocating and seeding it
// from the node's text on first use. A session without it makes the renderer
// keep a local buffer instead, which is enough for a static or read-only
// editor.
type EditorSession interface {
	RenderEditor(id domainnativeui.NodeID) *domainnativeui.EditorState
}

// editorView is the renderer state of one code editor.
type editorView struct {
	state  *editor.State
	buffer *editor.Buffer
	domain *domainnativeui.EditorState

	// domainVersion is the plugin-side buffer version already mirrored into
	// buffer, widgetVersion the renderer-side version already written back.
	// lastText is the text both sides agree on.
	domainVersion uint64
	widgetVersion uint64
	lastText      string

	languageFP    string
	diagnosticsFP string
	foldsFP       string
	completionsFP string
	selectionFP   string
	// selectionEventFP is the user selection last reported to the guest.
	selectionEventFP string
	scrollLine       int64

	pendingReplace string
	findFP         string
	lastFindQuery  string
}

// tabDrag is one pressed tab's reorder source.
type tabDrag struct {
	Node domainnativeui.NodeID
	From int
}

// popupRequest is one popup found during the main tree build; it is drawn as
// an overlay after the tree, when every anchor element exists.
type popupRequest struct {
	node *domainnativeui.Node
}

// popupState is the host-owned open state of one popup node. A popup starts
// open and stays closed after the user dismisses or commits it until the
// plugin patches its content.
type popupState struct {
	open        bool
	fingerprint string
	focused     bool
	// focusNext is the enabled-item position that the next build should focus.
	// Key input arrives between builds, so the handler records the target and
	// the build focuses the fresh element rather than a stale one.
	focusNext int
}

// codeEditor renders one code_editor node and mirrors the MyGo text buffer to
// and from the session's chunked editor state.
func (s *Surface) codeEditor(c *ui.Context, tree *domainnativeui.Tree,
	node *domainnativeui.Node) ui.Element {
	view := s.editorView(node)
	if view == nil {
		// The buffer limit is exhausted or the node is not an editor; the
		// ordinary text still shows something rather than an empty hole.
		return ui.Text(c, node.Text)
	}
	s.syncEditorText(node, view)

	tabSize := int(node.IntProp(domainnativeui.PropTabSize, 0))
	if tabSize < 1 || tabSize > 16 {
		tabSize = 0
	}
	spans := view.domain.Spans()
	sortEditorSpans(spans)
	folds := view.domain.Folds()
	spansFP := editorSpansFingerprint(spans)
	language := node.StringProp(domainnativeui.PropLanguage)
	if fingerprint := language + "\x00" + strconv.Itoa(tabSize) + "\x00" + spansFP; fingerprint != view.languageFP {
		view.languageFP = fingerprint
		view.buffer.SetLanguage(&editor.Language{
			Name:    language,
			TabSize: tabSize,
			Highlighter: func(snapshot editor.Snapshot, _ func()) editor.Highlighter {
				return &spanHighlighter{spans: spans, folds: folds, snapshot: snapshot}
			},
		})
	}
	s.syncEditorFolds(view)
	s.syncEditorDiagnostics(view)

	state := view.state
	state.Label = accessibleLabel(tree, node)
	state.ReadOnly = node.BoolProp(domainnativeui.PropReadOnly, false)
	state.TabSize = tabSize
	if node.BoolProp(domainnativeui.PropLineNumbers, true) {
		state.LineNumbers = editor.LineNumbersOn
	} else {
		state.LineNumbers = editor.LineNumbersOff
	}
	state.Theme = editorTheme(c.Theme())
	s.syncEditorCompletions(view)
	s.syncEditorSelection(view, node)

	state.OnCompletion = func(request editor.CompletionRequest) {
		s.emit(node.ID, domainnativeui.Event{
			Kind:  domainnativeui.EventCompletion,
			Index: int32(request.Offset), Text: request.Prefix,
		})
	}
	state.OnInput = func(event ui.InputEvent) bool {
		return s.editorInput(node, event)
	}
	s.syncEditorFind(view, node)
	state.RenderFindBar = s.findBarRenderer(c, node)

	if value, ok := node.Prop(domainnativeui.PropScrollLine); ok && value.Kind == domainnativeui.PropInt {
		if value.Int != view.scrollLine {
			view.scrollLine = value.Int
			state.ScrollTo(int(value.Int))
		}
	}

	element := editor.View(c, state)
	element = element.Label(accessibleLabel(tree, node))
	s.reportEditorSelection(node, view)
	if node.FloatProp(domainnativeui.PropHeight, 0) <= 0 &&
		node.FloatProp(domainnativeui.PropGrow, 0) <= 0 {
		element = element.Height(320)
	}
	return element
}

// reportEditorSelection tells the guest the editor's selected byte range.
// EventSelection normally names one item by Index; a code editor instead
// carries the range's start in Index and its end in Width, which is the event
// set's range-span field. Empty selections are reported too, so a guest that
// runs the selection can clear the range when the caret collapses.
func (s *Surface) reportEditorSelection(node *domainnativeui.Node, view *editorView) {
	selection := view.state.Selection()
	start, end := selection.Start(), selection.End()
	fingerprint := strconv.Itoa(start) + ":" + strconv.Itoa(end)
	if fingerprint == view.selectionEventFP {
		return
	}
	view.selectionEventFP = fingerprint
	s.emit(node.ID, domainnativeui.Event{
		Kind:  domainnativeui.EventSelection,
		Index: int32(start),
		Width: float32(end),
	})
}

// editorView returns the renderer state of one code editor, seeded from the
// session buffer when the session exposes one.
func (s *Surface) editorView(node *domainnativeui.Node) *editorView {
	if view := s.editors[node.ID]; view != nil {
		return view
	}
	var domain *domainnativeui.EditorState
	if session, ok := s.session.(EditorSession); ok {
		domain = session.RenderEditor(node.ID)
	}
	if domain == nil {
		domain = domainnativeui.NewEditorState()
		if node.Text != "" {
			if err := domain.ReplaceAll(node.Text); err != nil {
				return nil
			}
		}
		domain.ClearDirty()
	}
	text := domain.Text()
	buffer := editor.NewBuffer(text)
	view := &editorView{
		state:         &editor.State{Buffer: buffer},
		buffer:        buffer,
		domain:        domain,
		domainVersion: domain.Version(),
		widgetVersion: buffer.Version(),
		lastText:      text,
	}
	s.editors[node.ID] = view
	return view
}

// syncEditorText mirrors text both ways: a plugin-side change resets the
// MyGo buffer (and its undo history), a user edit is written back in chunks
// and reported as one input event.
func (s *Surface) syncEditorText(node *domainnativeui.Node, view *editorView) {
	if version := view.domain.Version(); version != view.domainVersion {
		text := view.domain.Text()
		if text != view.buffer.String() {
			view.buffer.Reset(text)
			// The buffer's selections moved with the reset; re-apply the
			// plugin-declared caret and selection.
			view.selectionFP = ""
		}
		view.lastText = text
		view.domainVersion = version
		view.widgetVersion = view.buffer.Version()
		return
	}
	if view.buffer.Version() == view.widgetVersion {
		return
	}
	text := view.buffer.String()
	offset, removed, inserted := textDifference(view.lastText, text)
	// Refuse an edit that cannot fit the editor buffer before writing any of
	// it, so a large paste leaves the plugin's text untouched.
	if len(view.lastText)-removed+len(inserted) > domainnativeui.MaxEditorBytes {
		view.buffer.Reset(view.lastText)
		view.widgetVersion = view.buffer.Version()
		return
	}
	if _, err := s.writeEditorText(view.domain, offset, removed, inserted); err != nil {
		// A chunk failed after earlier chunks landed. Restore the text both
		// sides agreed on so the plugin never sees a partial edit.
		_ = view.domain.ReplaceAll(view.lastText)
		view.buffer.Reset(view.lastText)
		view.domainVersion = view.domain.Version()
		view.widgetVersion = view.buffer.Version()
		return
	}
	view.lastText = text
	view.domainVersion = view.domain.Version()
	view.widgetVersion = view.buffer.Version()
	event := domainnativeui.Event{
		Kind: domainnativeui.EventInput, Index: int32(offset),
	}
	if len(inserted) <= domainnativeui.MaxTextBytes {
		event.Text = inserted
	}
	s.emit(node.ID, event)
}

// editorWriteChunk applies one chunk of a user edit to the session buffer. It
// is a variable so the package's internal test can fail a later chunk without
// a production hook; every caller still goes through the editor buffer.
var editorWriteChunk = func(domain *domainnativeui.EditorState,
	offset, remove uint32, text string) (domainnativeui.ByteRange, error) {
	return domain.Replace(offset, remove, text)
}

// writeEditorText applies one diff in chunks of at most EditorChunkBytes,
// never splitting a UTF-8 rune between chunks.
func (s *Surface) writeEditorText(domain *domainnativeui.EditorState,
	offset, remove int, insert string) (domainnativeui.ByteRange, error) {
	first := insert
	if len(first) > domainnativeui.EditorChunkBytes {
		first = first[:chunkBoundary(first, domainnativeui.EditorChunkBytes)]
	}
	changed, err := editorWriteChunk(domain, uint32(offset), uint32(remove), first)
	if err != nil {
		return domainnativeui.ByteRange{}, err
	}
	written := len(first)
	for written < len(insert) {
		rest := insert[written:]
		if len(rest) > domainnativeui.EditorChunkBytes {
			rest = rest[:chunkBoundary(rest, domainnativeui.EditorChunkBytes)]
		}
		if _, err := editorWriteChunk(domain, uint32(offset+written), 0, rest); err != nil {
			return domainnativeui.ByteRange{}, err
		}
		written += len(rest)
	}
	return changed, nil
}

// chunkBoundary cuts text at limit bytes, at a rune boundary when one is
// within a few bytes of it.
func chunkBoundary(text string, limit int) int {
	if limit >= len(text) {
		return len(text)
	}
	for offset := limit; offset > limit-(utf8.UTFMax-1) && offset > 0; offset-- {
		if utf8.RuneStart(text[offset]) {
			return offset
		}
	}
	return limit
}

// textDifference returns the common prefix, the common suffix, and the middle
// that replaced one text with another.
func textDifference(oldText, newText string) (offset, removed int, inserted string) {
	prefix := 0
	limit := min(len(oldText), len(newText))
	for prefix < limit && oldText[prefix] == newText[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < limit-prefix &&
		oldText[len(oldText)-1-suffix] == newText[len(newText)-1-suffix] {
		suffix++
	}
	return prefix, len(oldText) - prefix - suffix, newText[prefix : len(newText)-suffix]
}

// syncEditorDiagnostics repaints the diagnostics when the plugin replaced
// them, mapping the domain severity vocabulary to MyGo's.
func (s *Surface) syncEditorDiagnostics(view *editorView) {
	diagnostics := view.domain.Diagnostics()
	fingerprint := editorDiagnosticsFingerprint(diagnostics)
	if fingerprint == view.diagnosticsFP {
		return
	}
	view.diagnosticsFP = fingerprint
	items := make([]editor.Diagnostic, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		severity := editor.SeverityInfo
		switch diagnostic.Severity {
		case domainnativeui.DiagnosticError:
			severity = editor.SeverityError
		case domainnativeui.DiagnosticWarning:
			severity = editor.SeverityWarning
		}
		items = append(items, editor.Diagnostic{
			Start: int(diagnostic.Start), End: int(diagnostic.Start + diagnostic.Length),
			Severity: severity, Message: diagnostic.Message,
		})
	}
	view.state.SetDiagnostics(view.buffer.Version(), items)
}

// syncEditorFolds reconciles the plugin-declared folds with the editor's.
func (s *Surface) syncEditorFolds(view *editorView) {
	folds := view.domain.Folds()
	fingerprint := editorFoldsFingerprint(folds)
	if fingerprint == view.foldsFP {
		return
	}
	view.foldsFP = fingerprint
	want := make(map[int]bool, len(folds))
	for _, fold := range folds {
		want[int(fold.StartLine)] = true
	}
	for _, line := range view.state.Folded() {
		if !want[line] {
			view.state.Unfold(line)
		}
	}
	folded := make(map[int]bool)
	for _, line := range view.state.Folded() {
		folded[line] = true
	}
	for _, fold := range folds {
		if line := int(fold.StartLine); !folded[line] {
			view.state.Fold(line)
		}
	}
}

// syncEditorCompletions shows the plugin-supplied completions. The editor
// filters them by the word at the caret; the host adds none of its own.
func (s *Surface) syncEditorCompletions(view *editorView) {
	completions := view.domain.Completions()
	fingerprint := editorCompletionsFingerprint(completions)
	if fingerprint == view.completionsFP {
		return
	}
	view.completionsFP = fingerprint
	if len(completions) == 0 {
		view.state.ShowCompletions(-1, nil)
		return
	}
	items := make([]editor.Completion, 0, len(completions))
	for _, completion := range completions {
		items = append(items, editor.Completion{
			Label: completion.Label, Insert: completion.Insert, Detail: completion.Detail,
		})
	}
	view.state.ShowCompletions(-1, items)
}

// syncEditorSelection applies the plugin-declared caret and selection. A
// fingerprint keeps an unchanged property from overriding the user's caret
// every frame.
func (s *Surface) syncEditorSelection(view *editorView, node *domainnativeui.Node) {
	caret := node.IntProp(domainnativeui.PropCaret, -1)
	from := node.IntProp(domainnativeui.PropSelectionFrom, -1)
	to := node.IntProp(domainnativeui.PropSelectionTo, -1)
	fingerprint := strconv.FormatInt(caret, 10) + ":" +
		strconv.FormatInt(from, 10) + ":" + strconv.FormatInt(to, 10)
	if fingerprint == view.selectionFP {
		return
	}
	view.selectionFP = fingerprint
	if caret < 0 && from < 0 && to < 0 {
		return
	}
	if caret < 0 {
		caret = to
		if caret < 0 {
			caret = from
		}
	}
	if from < 0 || to < 0 || from == to {
		view.state.SetSelections(editor.Selection{Anchor: int(caret), Head: int(caret)})
		return
	}
	if caret == from {
		view.state.SetSelections(editor.Selection{Anchor: int(to), Head: int(from)})
	} else {
		view.state.SetSelections(editor.Selection{Anchor: int(from), Head: int(to)})
	}
}

// syncEditorFind opens the find bar on a declared query and prepares the
// declared replacement.
func (s *Surface) syncEditorFind(view *editorView, node *domainnativeui.Node) {
	query := node.StringProp(domainnativeui.PropFindQuery)
	replace := node.StringProp(domainnativeui.PropReplaceText)
	fingerprint := query + "\x00" + replace
	if fingerprint == view.findFP {
		return
	}
	view.findFP = fingerprint
	if replace != "" {
		view.pendingReplace = replace
	}
	if query != "" {
		view.state.Find(query)
		view.lastFindQuery = query
	}
}

// findBarRenderer wraps the default find bar to apply a declared replacement
// and to report a query the user typed.
func (s *Surface) findBarRenderer(c *ui.Context,
	node *domainnativeui.Node) func(*ui.Context, ui.Element, *editor.FindBar) {
	return func(context *ui.Context, bar ui.Element, find *editor.FindBar) {
		if view := s.editors[node.ID]; view != nil && view.pendingReplace != "" {
			find.SetReplacing(true)
			*find.Replacement() = view.pendingReplace
			view.pendingReplace = ""
		}
		editor.DefaultFindBar(context, bar, find)
		if view := s.editors[node.ID]; view != nil {
			if query := *find.Query(); query != view.lastFindQuery {
				view.lastFindQuery = query
				s.emit(node.ID, domainnativeui.Event{Kind: domainnativeui.EventFind, Text: query})
			}
		}
	}
}

// editorInput forwards keys to the guest and reports the clipboard, find,
// and fold chords. It returns false so the editor still performs the key.
func (s *Surface) editorInput(node *domainnativeui.Node, event ui.InputEvent) bool {
	if event.Kind == ui.InputCommand {
		switch event.Text {
		case "copy":
			s.emit(node.ID, domainnativeui.Event{Kind: domainnativeui.EventCopy})
		case "paste", "pasteAndMatchStyle":
			s.emit(node.ID, domainnativeui.Event{Kind: domainnativeui.EventPaste})
		case "cut":
			s.emit(node.ID, domainnativeui.Event{Kind: domainnativeui.EventCut})
		}
		return false
	}
	if event.Kind != ui.InputKeyDown && event.Kind != ui.InputKeyUp {
		return false
	}
	key, ok := mygoKeyToNative(event.Key)
	if !ok {
		return false
	}
	if event.Kind == ui.InputKeyDown && event.Key == ui.KeyTab &&
		(event.Mods == 0 || event.Mods == ui.Shift) && !s.session.CapturesKeys() {
		s.moveFocus(event.Mods == ui.Shift)
		return true
	}
	down := event.Kind == ui.InputKeyDown
	if command, _ := s.session.Key(nativeMods(event.Mods), key, down); command != "" {
		return true
	}
	if !down {
		return false
	}
	command, ok := editorCommand(event.Mods, event.Key)
	if !ok {
		return false
	}
	native := domainnativeui.Event{
		Kind: domainnativeui.EventFold,
		Key:  key, Mods: nativeMods(event.Mods),
	}
	switch command {
	case editor.Copy:
		native.Kind = domainnativeui.EventCopy
	case editor.Paste:
		native.Kind = domainnativeui.EventPaste
	case editor.Cut:
		native.Kind = domainnativeui.EventCut
	case editor.Find, editor.FindReplace:
		native.Kind = domainnativeui.EventFind
	case editor.Fold, editor.Unfold, editor.ToggleFold, editor.FoldAll, editor.UnfoldAll:
		native.Kind = domainnativeui.EventFold
	default:
		return false
	}
	s.emit(node.ID, native)
	return false
}

// editorCommand looks up a single-chord editor command.
func editorCommand(mods ui.Modifiers, key ui.Key) (editor.Command, bool) {
	for _, binding := range editor.DefaultBindings() {
		if binding.ThenKey != 0 {
			continue
		}
		if binding.Mods == mods && binding.Key == key {
			return binding.Command, true
		}
	}
	return editor.NoCommand, false
}

// spanHighlighter paints the plugin-supplied spans. It holds the spans the
// language was made with, so a spans patch only changes lines through a new
// Language.
type spanHighlighter struct {
	spans    []domainnativeui.EditorSpan
	folds    []domainnativeui.EditorFold
	snapshot editor.Snapshot
}

func (h *spanHighlighter) Edit(_, new editor.Snapshot, _ []editor.Change) {
	h.snapshot = new
}

func (h *spanHighlighter) Highlight(int, time.Duration) bool { return true }

func (h *spanHighlighter) Tokens(line int, text string, dst []editor.Token) ([]editor.Token, bool) {
	if line < 0 || line >= h.snapshot.LineCount() {
		return dst, true
	}
	start, end := h.snapshot.LineStart(line), h.snapshot.LineEnd(line)
	if len(h.spans) == 0 || end <= start {
		return dst, true
	}
	cursor := start
	for _, span := range h.spans {
		spanStart := int(span.Start)
		spanEnd := spanStart + int(span.Length)
		if spanEnd <= cursor {
			continue
		}
		if spanStart >= end {
			break
		}
		if spanStart > cursor {
			dst = append(dst, editor.Token{End: spanStart - start, Kind: editor.TokenText})
		}
		spanStart = max(spanStart, cursor)
		spanEnd = min(spanEnd, end)
		if spanEnd <= spanStart {
			continue
		}
		dst = append(dst, editor.Token{
			End: spanEnd - start, Kind: syntaxTokenKind(span.Token),
		})
		cursor = spanEnd
	}
	if cursor < end {
		dst = append(dst, editor.Token{End: end - start, Kind: editor.TokenText})
	}
	return dst, true
}

// FoldEnd makes the plugin's folds the editor's.
func (h *spanHighlighter) FoldEnd(line int) (int, bool) {
	for _, fold := range h.folds {
		if int(fold.StartLine) == line {
			end := int(fold.EndLine)
			if h.snapshot.LineCount() > 0 {
				end = min(end, h.snapshot.LineCount()-1)
			}
			return end, true
		}
	}
	return 0, false
}

// syntaxTokenKind maps a semantic syntax token to the editor's token kinds.
func syntaxTokenKind(token domainnativeui.Token) editor.TokenKind {
	switch token {
	case domainnativeui.TokenSyntaxKeyword:
		return editor.TokenKeyword
	case domainnativeui.TokenSyntaxString:
		return editor.TokenString
	case domainnativeui.TokenSyntaxNumber:
		return editor.TokenNumber
	case domainnativeui.TokenSyntaxComment:
		return editor.TokenComment
	case domainnativeui.TokenSyntaxFunction:
		return editor.TokenFunction
	case domainnativeui.TokenSyntaxType:
		return editor.TokenType
	case domainnativeui.TokenSyntaxOperator:
		return editor.TokenOperator
	case domainnativeui.TokenSyntaxVariable:
		return editor.TokenVariable
	case domainnativeui.TokenSyntaxError:
		return editor.TokenInvalid
	}
	return editor.TokenText
}

// sortEditorSpans orders spans by start, the shorter first on a tie, so the
// highlighter can walk them in one pass.
func sortEditorSpans(spans []domainnativeui.EditorSpan) {
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start != spans[j].Start {
			return spans[i].Start < spans[j].Start
		}
		return spans[i].Length < spans[j].Length
	})
}

// editorTheme follows the window theme, with no built-in palette: every
// color is derived from the active theme.
func editorTheme(theme *ui.Theme) *editor.Theme {
	code := &editor.Theme{
		Background:        theme.Background,
		Text:              theme.Text,
		LineNumber:        theme.TextMuted,
		ActiveLineNumber:  theme.Text,
		ActiveLine:        theme.SurfaceHover,
		Selection:         theme.Selection,
		InactiveSelection: theme.Selection.Alpha(0.55),
		Cursor:            theme.Accent,
		MatchingBracket:   theme.Accent.Alpha(0.6),
		Match:             theme.Accent.Alpha(0.25),
		CurrentMatch:      theme.Accent.Alpha(0.45),
		Occurrence:        theme.Selection.Alpha(0.5),
		IndentGuide:       theme.Border.Alpha(0.6),
		ActiveIndentGuide: theme.Border,
		WrapGuide:         theme.Border.Alpha(0.6),
		Whitespace:        theme.TextMuted.Alpha(0.45),
		Error:             theme.Danger,
		Warning:           theme.Warning,
		Info:              theme.Accent,
		Hint:              theme.TextMuted,
		Added:             theme.Success,
		Deleted:           theme.Danger,
		Modified:          theme.Warning,
	}
	colors := map[editor.TokenKind]ui.Color{
		editor.TokenText:        theme.Text,
		editor.TokenKeyword:     theme.Accent,
		editor.TokenType:        theme.Warning,
		editor.TokenFunction:    theme.Accent,
		editor.TokenVariable:    theme.Text,
		editor.TokenProperty:    theme.Text,
		editor.TokenConstant:    theme.Warning,
		editor.TokenNumber:      theme.Warning,
		editor.TokenString:      theme.Success,
		editor.TokenEscape:      theme.Warning,
		editor.TokenRegexp:      theme.Success,
		editor.TokenComment:     theme.TextMuted,
		editor.TokenOperator:    theme.Text,
		editor.TokenPunctuation: theme.TextMuted,
		editor.TokenTag:         theme.Accent,
		editor.TokenAttribute:   theme.Warning,
		editor.TokenMeta:        theme.Accent,
		editor.TokenHeading:     theme.Accent,
		editor.TokenEmphasis:    theme.Text,
		editor.TokenStrong:      theme.Text,
		editor.TokenLink:        theme.Accent,
		editor.TokenCode:        theme.Success,
		editor.TokenInserted:    theme.Success,
		editor.TokenDeleted:     theme.Danger,
		editor.TokenInvalid:     theme.Danger,
	}
	for kind := editor.TokenText; kind <= editor.TokenInvalid; kind++ {
		style := editor.TokenStyle{Color: colors[kind]}
		if style.Color == (ui.Color{}) {
			style.Color = theme.Text
		}
		switch kind {
		case editor.TokenHeading, editor.TokenStrong:
			style.Bold = true
		case editor.TokenEmphasis:
			style.Italic = true
		}
		code.Tokens[kind] = style
	}
	return code
}

// richTabs reports whether a tabs node uses tab_item children rather than
// plain labels.
func richTabs(tree *domainnativeui.Tree, node *domainnativeui.Node) bool {
	for _, childID := range node.Children {
		child, ok := tree.Nodes[childID]
		if ok && child != nil && child.Kind == domainnativeui.NodeTabItem {
			return true
		}
	}
	return false
}

// tabbed renders tabs with labels, dirty markers, close buttons, and drag
// reordering. The row scrolls sideways when the tabs overflow.
func (s *Surface) tabbed(c *ui.Context, anchors popupAnchors, tree *domainnativeui.Tree,
	node *domainnativeui.Node) ui.Element {
	var items []*domainnativeui.Node
	for _, childID := range node.Children {
		child, ok := tree.Nodes[childID]
		if !ok || child == nil || child.BoolProp(domainnativeui.PropHidden, false) {
			continue
		}
		items = append(items, child)
	}
	selectedPtr := s.syncedChoice(node, int(node.IntProp(domainnativeui.PropSelected, 0)))
	if *selectedPtr >= len(items) {
		*selectedPtr = len(items) - 1
	}
	if *selectedPtr < 0 {
		*selectedPtr = 0
	}
	disabled := node.BoolProp(domainnativeui.PropDisabled, false)
	scroll := ui.ScrollHorizontal(c).Scrollbars(false)
	var list ui.Element
	scroll = scroll.Children(func() {
		parts := ui.TabsBase(c, selectedPtr, len(items))
		list = parts.List.Gap(2)
		list = list.Children(func() {
			for index, item := range items {
				s.tabItem(c, anchors, node, parts, item, index, *selectedPtr == index, disabled)
			}
		})
	})
	if disabled {
		scroll = scroll.Disabled(true)
	}
	if list.Changed() {
		s.emit(node.ID, domainnativeui.Event{
			Kind: domainnativeui.EventChange, Index: int32(*selectedPtr),
		})
	}
	return scroll
}

// tabItem draws one tab and its close affordance, and reports drops on it.
func (s *Surface) tabItem(c *ui.Context, anchors popupAnchors, tabs *domainnativeui.Node,
	parts ui.TabsParts, item *domainnativeui.Node, index int, selected, disabled bool) {
	label := item.Text
	if label == "" {
		label = item.StringProp(domainnativeui.PropLabel)
	}
	tab := parts.Tab(index).Padding(4, 8).Gap(4).AlignItems(ui.Center)
	if selected {
		tab = tab.Background(c.Theme().SurfaceHover).Radius(c.Theme().Radius)
	}
	closed := false
	tab.Children(func() {
		ui.Text(c, label).FontSize(12).SingleLine()
		if item.BoolProp(domainnativeui.PropDirty, false) {
			ui.Text(c, "•").FontSize(12).TextColor(c.Theme().Accent)
		}
		if item.BoolProp(domainnativeui.PropClosable, false) {
			close := ui.ButtonBase(c).Role(ui.RoleButton).
				Label(locales.In(c.Locale()).MenuCloseTab()).
				Children(func() {
					ui.Text(c, "×").FontSize(12).TextColor(c.Theme().TextMuted)
				})
			if close.Clicked() && !disabled {
				closed = true
				s.emit(tabs.ID, domainnativeui.Event{
					Kind: domainnativeui.EventClose, Index: int32(index), Text: label,
				})
			}
		}
	})
	anchors[item.ID] = tab
	if disabled || closed {
		return
	}
	tab = tab.Drag(tabDrag{Node: tabs.ID, From: index})
	if source, ok := ui.Drop[tabDrag](tab); ok && source.Node == tabs.ID {
		s.emit(tabs.ID, domainnativeui.Event{
			Kind: domainnativeui.EventReorder, Index: int32(source.From),
			Width: float32(index), Text: label,
			Related: domainnativeui.IDFromNode(item.ID),
		})
	}
}

// popup records a popup node for the overlay pass. Popups never take room in
// the tree they are declared in.
func (s *Surface) popup(node *domainnativeui.Node) ui.Element {
	s.pendingPopups = append(s.pendingPopups, popupRequest{node: node})
	return ui.Element{}
}

// renderPopups draws every popup found in this frame's tree and follows the
// open state of each. A popup reopens when the plugin patches its content.
func (s *Surface) renderPopups(c *ui.Context, anchors popupAnchors, tree *domainnativeui.Tree) {
	for round := 0; round < 8 && len(s.pendingPopups) > 0; round++ {
		requests := s.pendingPopups
		s.pendingPopups = nil
		for _, request := range requests {
			s.renderPopup(c, anchors, tree, request.node)
		}
	}
}

func (s *Surface) renderPopup(c *ui.Context, anchors popupAnchors, tree *domainnativeui.Tree,
	node *domainnativeui.Node) {
	state := s.popupState(node, tree)
	if state == nil || !state.open {
		return
	}
	anchor, hasAnchor := anchors.popupAnchor(tree, node)
	modal := node.BoolProp(domainnativeui.PropModal, false) || !hasAnchor
	var element ui.Element
	if modal {
		element = ui.Modal(c, &state.open, func() {
			ui.Column(c).Role(ui.RoleMenu).Gap(2).Children(func() {
				s.popupPanel(c, tree, node, state)
			})
		})
	} else {
		element = ui.PopoverBase(c, anchor, &state.open, func(panel ui.Element) {
			panel.Role(ui.RoleMenu).Gap(2).Padding(4).
				Background(c.Theme().Surface).BorderWidth(1).
				BorderColor(c.Theme().Border).Radius(c.Theme().Radius).
				FocusGroup(ui.Vertical)
			s.popupPanel(c, tree, node, state)
		})
	}
	if element.Dismissed() {
		state.open = false
		s.emit(node.ID, domainnativeui.Event{Kind: domainnativeui.EventCancel})
	}
}

// popupState returns the live open state of one popup, reopening it when the
// plugin changed its content since the user dismissed it.
func (s *Surface) popupState(node *domainnativeui.Node,
	tree *domainnativeui.Tree) *popupState {
	fingerprint := popupFingerprint(tree, node)
	state := s.popups[node.ID]
	if state == nil {
		state = &popupState{open: true, fingerprint: fingerprint}
		s.popups[node.ID] = state
		return state
	}
	if fingerprint != state.fingerprint {
		state.fingerprint = fingerprint
		state.open = true
		state.focused = false
		state.focusNext = -1
	}
	return state
}

// popupFingerprint changes when the plugin repatches the anchor, the modal
// flag, or the items of a popup.
func popupFingerprint(tree *domainnativeui.Tree, node *domainnativeui.Node) string {
	var builder strings.Builder
	builder.WriteString(strconv.FormatBool(node.BoolProp(domainnativeui.PropModal, false)))
	builder.WriteByte(0)
	if value, ok := node.Prop(domainnativeui.PropAnchor); ok && value.Kind == domainnativeui.PropRef {
		if id, ok := value.Ref.NodeID(); ok {
			builder.WriteString(strconv.FormatUint(uint64(id), 10))
		}
	}
	for _, childID := range node.Children {
		child, ok := tree.Nodes[childID]
		if !ok || child == nil {
			continue
		}
		builder.WriteByte(0)
		builder.WriteString(strconv.FormatBool(child.BoolProp(domainnativeui.PropHidden, false)))
		builder.WriteByte(0)
		builder.WriteString(strconv.FormatBool(child.BoolProp(domainnativeui.PropDisabled, false)))
		builder.WriteByte(0)
		builder.WriteString(child.Text)
		builder.WriteByte(0)
		builder.WriteString(child.StringProp(domainnativeui.PropLabel))
	}
	return builder.String()
}

// popupAnchor resolves the anchor element the popup attaches to. It is
// available only when the anchor node was drawn in this frame.
func (anchors popupAnchors) popupAnchor(tree *domainnativeui.Tree,
	node *domainnativeui.Node) (ui.Element, bool) {
	value, ok := node.Prop(domainnativeui.PropAnchor)
	if !ok || value.Kind != domainnativeui.PropRef {
		return ui.Element{}, false
	}
	id, ok := value.Ref.NodeID()
	if !ok {
		return ui.Element{}, false
	}
	if _, exists := tree.Nodes[id]; !exists {
		return ui.Element{}, false
	}
	anchor, ok := anchors[id]
	return anchor, ok
}

// popupPanel builds the items of one popup into the panel being built.
func (s *Surface) popupPanel(c *ui.Context, tree *domainnativeui.Tree,
	node *domainnativeui.Node, state *popupState) {
	var items []ui.Element
	focused := state.focused
	enabled := 0
	for index, childID := range node.Children {
		item, ok := tree.Nodes[childID]
		if !ok || item == nil || item.BoolProp(domainnativeui.PropHidden, false) {
			continue
		}
		label := item.Text
		if label == "" {
			label = item.StringProp(domainnativeui.PropLabel)
		}
		disabled := item.BoolProp(domainnativeui.PropDisabled, false)
		if label == "" {
			ui.Divider(c)
			continue
		}
		element := ui.Row(c).Padding(4, 8).Radius(c.Theme().Radius).
			Role(ui.RoleMenuItem).Label(label).Focusable().Children(func() {
			ui.Text(c, label).FontSize(12)
		})
		if disabled {
			element = element.Disabled(true)
			continue
		}
		if state.focusNext == enabled || !focused && state.focusNext < 0 {
			element = element.Focus()
			focused = true
			state.focused = true
		}
		if element.Clicked() {
			state.open = false
			s.emit(node.ID, domainnativeui.Event{
				Kind: domainnativeui.EventCommit, Index: int32(index), Text: label,
			})
		}
		items = append(items, element)
		enabled++
	}
	state.focusNext = -1
	// Keep Tab and the arrows inside the popup: with the items as one focus
	// scope, they move between the enabled items instead of leaving for the
	// rest of the view.
	for i := range items {
		index := i
		items[i] = items[i].HandleInput(func(event ui.InputEvent) bool {
			if event.Kind != ui.InputKeyDown || event.Mods != 0 && event.Mods != ui.Shift {
				return false
			}
			next := -1
			switch event.Key {
			case ui.KeyTab, ui.KeyDown:
				next = (index + 1) % len(items)
			case ui.KeyUp:
				next = (index - 1 + len(items)) % len(items)
			case ui.KeyHome:
				next = 0
			case ui.KeyEnd:
				next = len(items) - 1
			default:
				return false
			}
			if event.Key == ui.KeyTab && event.Mods == ui.Shift {
				next = (index - 1 + len(items)) % len(items)
			}
			state.focusNext = next
			return true
		})
	}
}

// split lays out at most two children horizontally or vertically, sharing
// the room by ratio.
func (s *Surface) split(c *ui.Context, anchors popupAnchors, tree *domainnativeui.Tree,
	node *domainnativeui.Node) ui.Element {
	orientation := domainnativeui.Orientation(node.IntProp(domainnativeui.PropOrientation, 0))
	ratio := node.FloatProp(domainnativeui.PropRatio, 0.5)
	if ratio <= 0 || ratio >= 1 {
		ratio = 0.5
	}
	ratio = min(max(ratio, 0.05), 0.95)
	children := make([]domainnativeui.NodeID, 0, 2)
	for _, childID := range node.Children {
		if len(children) == 2 {
			break
		}
		children = append(children, childID)
	}
	var element ui.Element
	switch orientation {
	case domainnativeui.OrientationVertical:
		element = ui.Column(c)
	default:
		element = ui.Row(c)
	}
	element = element.Children(func() {
		for index, childID := range children {
			grow := 1.0
			if len(children) == 2 {
				if index == 0 {
					grow = ratio
				} else {
					grow = 1 - ratio
				}
			}
			child := s.renderNode(c, anchors, tree, childID)
			child.Grow(float32(grow))
		}
	})
	return element
}

// status renders a one-line status row: its label, an optional progress bar,
// and any child content.
func (s *Surface) status(c *ui.Context, anchors popupAnchors, tree *domainnativeui.Tree,
	node *domainnativeui.Node) ui.Element {
	text := node.Text
	if text == "" {
		text = node.StringProp(domainnativeui.PropLabel)
	}
	_, hasValue := node.Prop(domainnativeui.PropValue)
	_, hasMin := node.Prop(domainnativeui.PropMin)
	_, hasMax := node.Prop(domainnativeui.PropMax)
	showProgress := hasValue || hasMin || hasMax
	children := append([]domainnativeui.NodeID(nil), node.Children...)
	element := ui.Row(c).Gap(8).AlignItems(ui.Center).Role(ui.RoleStatus)
	return element.Children(func() {
		if text != "" {
			ui.Text(c, text).FontSize(12)
		}
		if showProgress {
			s.progress(c, node).Width(120)
		}
		for _, childID := range children {
			s.renderNode(c, anchors, tree, childID)
		}
	})
}

// editorSpansFingerprint identifies a span set, so a recreated language
// invalidates the editor's cached line tokens.
func editorSpansFingerprint(spans []domainnativeui.EditorSpan) string {
	var builder strings.Builder
	for _, span := range spans {
		builder.WriteString(strconv.FormatUint(uint64(span.Start), 10))
		builder.WriteByte(':')
		builder.WriteString(strconv.FormatUint(uint64(span.Length), 10))
		builder.WriteByte(':')
		builder.WriteString(strconv.Itoa(int(span.Token)))
		builder.WriteByte(';')
	}
	return builder.String()
}

func editorDiagnosticsFingerprint(diagnostics []domainnativeui.EditorDiagnostic) string {
	var builder strings.Builder
	for _, diagnostic := range diagnostics {
		builder.WriteString(strconv.FormatUint(uint64(diagnostic.Start), 10))
		builder.WriteByte(':')
		builder.WriteString(strconv.FormatUint(uint64(diagnostic.Length), 10))
		builder.WriteByte(':')
		builder.WriteString(strconv.Itoa(int(diagnostic.Severity)))
		builder.WriteByte(':')
		builder.WriteString(diagnostic.Message)
		builder.WriteByte(';')
	}
	return builder.String()
}

func editorFoldsFingerprint(folds []domainnativeui.EditorFold) string {
	var builder strings.Builder
	for _, fold := range folds {
		builder.WriteString(strconv.FormatUint(uint64(fold.StartLine), 10))
		builder.WriteByte(':')
		builder.WriteString(strconv.FormatUint(uint64(fold.EndLine), 10))
		builder.WriteByte(';')
	}
	return builder.String()
}

func editorCompletionsFingerprint(completions []domainnativeui.EditorCompletion) string {
	var builder strings.Builder
	for _, completion := range completions {
		builder.WriteString(completion.Label)
		builder.WriteByte(0)
		builder.WriteString(completion.Insert)
		builder.WriteByte(0)
		builder.WriteString(completion.Detail)
		builder.WriteByte(';')
	}
	return builder.String()
}
