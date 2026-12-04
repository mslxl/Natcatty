# Tern command lenses: one pane document, one selection, one caret

Status: research
Date: 2026-12-03
Scope: how Tern (Stencil's terminal, docs at
<https://docs.stencil.so/tern/>) implements command lenses / blocks, and why
Natcatty's `lens-block-rework` branch still cannot select across commands, copies
text in a format that differs from what the program produced, and maintains
carets and selections by hand in many places. Tern is closed source; its plugin
SDK docs are the primary source. Every Tern claim below cites its docs page;
direct quotations are marked, and inferences are labelled.

Sources verified against (2026-12-03):

- Tern Plugin SDK docs, raw Markdown fetched from
  `https://docs.stencil.so/tern/<page>.md`. Every Tern claim cites the page URL.
- Natcatty worktree at `lens-block-rework`, commit `0a8ac150c`; no code was
  changed for this note. Natcatty paths below are relative to the repo root.
- MyGo v0.10.0 (`go.mod:21`, replaced by `./third_party/mygo` at `go.mod:117`).
  The submodule is not populated in this worktree, so the MyGo quotations and
  line numbers are from the module cache copy at
  `/Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/`.

---

## 1. Summary

Tern's lens system is not a widget system with a "lens block" added to it. A
pane is one scrollback document composed of fixed-height grid-row runs and
surface blocks at their natural height; selection, mouse reporting, links, find
and the cursor all resolve against that one composed layout
(`protocol/surfaces.md`). A command lens diverts the command's output into a
block that keeps the raw bytes and a lens view as two children of the same node;
the block's Copy always reads its raw child and copies "the raw output as plain
text, as a terminal of the capture's width shows it" (`elements/work.md`). Carets and text
selections are Tern's own rendering layer; programs own text models for editable
fields, and list/table row selection is program state that never takes focus
(`protocol/input.md`, `elements/lists.md`, `elements/data.md`). Lens claims are
declarative manifest globs so every replica of a pane reaches the same block
decision, and views travel out of band because the pane's output stream is the
shell's raw stream shared by all replicas (`concepts/architecture.md`).

Natcatty inverted this: one command becomes several unrelated flow elements
(startup band, captured prompt band, per-block body, live grid), each with its
own selection mechanism. A raw block is one MyGo `Selectable` container, a lens
body is another, the live screen is a hand-written cell selection, prompt rows
have no selection at all, and each copy path derives text from a different
representation. That structure directly produces the three reported symptoms
(Section 3). A Tern-shaped redesign means one transcript model with canonical
raw text, one selection coordinate space and owner, and native lens views
rendered as projections rather than as independent focusable widget trees
(Section 5).

---

## 2. Tern's model

### 2.1 A pane is one document; blocks are surfaces in its layout

Tern's pane is not a terminal plus a transcript widget. The scrollback is part
of the live document:

> "A **surface** is a document a program shows in its pane. Everything in a live
> surface stays editable at any time, including the parts that scrolled up into
> history: scrollback is part of the document, not a sealed record of past rows."
> — <https://docs.stencil.so/tern/protocol/surfaces.md>

A surface occupies one grid row, its anchor, regardless of how tall its content
is:

> "An inline or flow surface occupies exactly one grid row, its **anchor**. ...
> The anchor is the only row the surface takes in the grid's arithmetic, so nodes
> deep in the scrollback can grow, shrink, appear or vanish without moving,
> inserting or rewrapping a single grid row. ... Snapshots carry it with its
> document."
> — <https://docs.stencil.so/tern/protocol/surfaces.md>

The composed pane is therefore rows plus surfaces, and every interaction goes
through that composition:

> "Tern draws the pane as runs of grid rows at a fixed height separated by
> surface blocks at their natural height. Selection, mouse reporting, links,
> find and the cursor all go through that layout."
> — <https://docs.stencil.so/tern/protocol/surfaces.md>

This sentence is the documented basis for cross-command selection: there is no
"selection inside a block" API in the docs, and selection is described as
operating over the one layout that contains grid rows and every surface
document (Section 2.3 marks how far that inference goes). Command-lens blocks
are explicitly part of that scrollback: after a shell prompt, "Flow surfaces
and Tern's own command-lens blocks stay: they are command output"
(`protocol/surfaces.md`), and a restored pane brings "command blocks back
closed in the scrollback, read-only, where their anchor rows were"
(`protocol/operations.md`).

The same object model explains why a block can be tall without becoming a
separate scroll area: the block is a surface at natural height, anchored to one
row, and the pane scrolls the composition.

### 2.2 A command lens: claim, capture, raw, view

The lens pipeline is documented as a sequence:

> "When a shell with Tern's integration starts a command, it reports the command
> line. Then: 1. Tern reads the line as a simple command. A line that isn't one
> stays plain terminal output. 2. It tries the plugins' `match` globs. On a
> match, the command's output is diverted into a block that the claiming lens
> reads. 3. Otherwise it asks the built-in lenses ..."
> — <https://docs.stencil.so/tern/guides/lenses.md>

The raw/view split is the defining property of the lens block:

> "**A node** replaces the raw output in the block. The block keeps its
> Native/Raw toggle, and Copy still copies the raw text."
> — <https://docs.stencil.so/tern/guides/lenses.md>

The block element's own page spells out that the view is one child among two:

> "The block shows `native` when there is one and Settings › Terminal › **Native
> command output** is on, else `raw` ... Only the shown child is mounted, so
> switching redraws the block."
> — <https://docs.stencil.so/tern/elements/work.md>

> "Tern wraps your view in a `col` with id `native` and inserts it as the
> block's first child, before `raw` (an `ansi` node with the captured bytes)."
> — <https://docs.stencil.so/tern/elements/work.md>

And the block's Copy is explicitly canonical, not view text:

> "Copy runs the `copy` action: it copies the raw output as plain text, as a
> terminal of the capture's width shows it."
> — <https://docs.stencil.so/tern/elements/work.md>

The same rule appears in the protocol's action table: `copy` copies "Markdown
source for md, raw text for code, ansi and text, a block's raw output"
(`https://docs.stencil.so/tern/protocol/input.md`). The `ansi` child defines
what "as a terminal ... shows it" means: it "wraps at the block's width and
reflows when it changes; a bare `\n` moves to the next line's start, as a pty
would" (`https://docs.stencil.so/tern/elements/text.md`).

Lens capture is line-oriented on the host side, but the raw bytes stay in the
block. The lens sees logical lines with escapes applied, soft-wrapped rows
joined, and trailing blanks trimmed:

> "`text` has escape sequences already applied: colors are gone, a line a
> progress bar rewrote with `\r` arrives as it finally looked, and rows the
> terminal soft-wrapped are joined back into one line. Trailing blanks are
> trimmed."
> — <https://docs.stencil.so/tern/guides/lenses.md>

The worker's capture state is disposable; the block is the durable object and
holds enough to rebuild the state:

> "When an event arrives for a block whose state is gone, the worker rebuilds it
> from what the block keeps (the command line, the working directory, the raw
> output and the exit status) ... it feeds the saved raw output through `line`,
> re-split at the width it was captured at"
> — <https://docs.stencil.so/tern/guides/lenses.md>

> "the block still holds its command line, working directory, raw output, width
> and exit status."
> — <https://docs.stencil.so/tern/concepts/lifecycle.md>

This is a stronger statement than the guide: the capture width is part of the
block's persisted data, not a current view property. Copy and rehydration can
therefore be width-stable even when the window is narrower or wider than the
capture.

### 2.3 Selection and copy semantics

For `ansi` output — the raw child of a lens block — the docs define gestures,
copy text, and the way a selection ends:

> "The mouse selects the output as in the terminal: a drag selects cells from
> the press, line by line; a double click selects a word, a triple click a line,
> and ⇧-click extends the selection. Tern's copy (the Copy shortcut, the context
> menu's Copy, Copy on select) takes the selected text, a line break ending each
> output line and blank cells past a line's text left out. A press anywhere else
> ends the selection."
> — <https://docs.stencil.so/tern/elements/text.md>

That is Tern's canonical text derivation for raw output: one line break per
output line, and cells past a line's actual text are not part of the copied
bytes. ANSI colors are display state; they do not enter the copied text (they
cannot: the clipboard carries plain text). `\r` rewrites and soft wraps have
already been normalized into logical output lines for the lens, while the raw
child still draws at capture width.

What is selectable: Tern's text selection is Tern's own, not the program's:

> "Hover, scrolling, text selection, tooltips and the context menu are Tern's
> own."
> — <https://docs.stencil.so/tern/protocol/input.md>

Selection is described as going through the composed layout quoted in 2.1.
That is strong evidence for one selection space in which a selection can begin
in a grid-row run, enter a surface block (including a lens block), and leave
again on the other side, but the docs do not state cross-surface selection or
its byte joins explicitly. The mechanism (one layout, one selection, blocks at
natural height) is documented; treat the cross-boundary gesture and its
clipboard text as an inference from that sentence plus the per-node `copy`
rules. Prompts are grid rows in the same layout, so inference puts them in the
same selectable space; whether Tern has a special rule that excludes prompt
semantics is not documented.

What ends or clears a selection: "A press anywhere else ends the selection"
(`elements/text.md`). In a natively edited text field, typing, pasting, IME
commits, backspace/delete, cut replace the selection, and "a plain arrow
collapses it" (`protocol/input.md`). A selection that spans structural content
is invalidated by whatever removes that content; anchor rows govern surface
lifetime (`protocol/surfaces.md`), and retention can drop finished blocks
(`protocol/operations.md`). The docs do not describe a separate "selection
survived retention" rule (open question, Section 6).

Copy is defined per node kind, not per widget implementation:
`https://docs.stencil.so/tern/protocol/input.md` lists Markdown source for `md`,
raw text for `code`, `ansi` and `text`, a block's raw output, and `href` when
present. A block's own Copy action is therefore raw output regardless of which
view is mounted. What a text selection inside a rendered native view copies is
not separately specified; that is Open question 1.

### 2.4 Paste: one Tern-owned path, one text

Keys, including pasted text, reach ordinary programs as pty input:

> "Keys reach the program as pty input: the kitty keyboard protocol, bracketed
> paste."
> — <https://docs.stencil.so/tern/protocol/input.md>

A TSP block's Lua receives a paste as one key event:

> "A paste arrives as one call with `name = "paste"` and `text` holding the
> pasted text, newlines included."
> — <https://docs.stencil.so/tern/guides/blocks.md>

When a composer in `dock` is focused and the user chooses Reply with Selection,
the quoted text is delivered "the way any paste reaches you: bracketed, or as a
paste event with mode 5522" (`https://docs.stencil.so/tern/protocol/input.md`,
"Replying"). The first form is the ordinary pty path; the second is the
app-read offer for a program that reads the clipboard itself (inference from
that sentence). A block's `key` event above is the same paste reported to Lua
rather than written to a pty.

The important structural point is that paste is one Tern-owned path: either
bracketed bytes on the pty or a single paste event carrying the clipboard text.
A rendered widget cannot invent a different byte format on the way in. There is
no per-block paste path that reformats the text. Natcatty already has this
property (Section 3.4) — its paste path is bracketed-paste aware
(`ui/terminal/paste.go:22-30`, `:106-141`). The reported format inconsistency is
therefore on the copy/canonical-text side, not in the pty encoder.

### 2.5 Caret, selection, focus, undo, IME, typeahead ownership

Tern draws the text and caret; the program owns the text model:

> "Tern draws the text, the caret, the selection and decorations; it never edits
> the text itself. Keys reach your program, and your program answers with new
> `text` and `cursor` props."
> — <https://docs.stencil.so/tern/elements/input.md>

A focused `editor` or `input` shows Tern's caret, but the program's `cursor` and
`anchor` props are the model when native editing is off:

> "A focused `editor` or `input` (the `focus` op) shows Tern's caret, but the
> text model is yours: you answer keys with `text` or `splice` ops and a new
> `cursor`. IME composition happens in Tern's hidden text area, is drawn as
> preedit at the field's caret, and is committed to the pty as typed text."
> — <https://docs.stencil.so/tern/protocol/input.md>

Focus is a protocol op naming the one node that owns the caret and IME:

> "The `editor` or `input` that owns the caret and IME, or none."
> — <https://docs.stencil.so/tern/protocol/documents.md>

With the optional `edit` and `undo` features, Tern keeps a native selection and
undo gestures and sends structured `edit`/`undo` events; the program applies
them to its own text model and history:

> "With the `edit` program feature in your `hello`, Tern keeps a selection of
> its own in your `editor` and `input` fields, as a GUI text field has ... For a
> program without `edit` every key stays the program's, since a key acting on
> Tern's selection would reach it as an event it drops."
> — <https://docs.stencil.so/tern/protocol/input.md>

> "Tern draws its selection instead of your `cursor` and `anchor` until the text
> changes. With a selection, typing, pasting, IME commits, ⌫, ⌦ ... replace it,
> ⌘C copies it locally, and a plain arrow collapses it."
> — <https://docs.stencil.so/tern/protocol/input.md>

> "the history is yours, each `edit` event one step."
> — <https://docs.stencil.so/tern/protocol/input.md>

Typeahead is also Tern-managed display state: while a program cannot read input,
Tern holds typed text, draws it at the caret, and only later writes it to the
pty (`protocol/input.md`, "Typeahead"). IME composition is Tern's hidden text
area, placed at the focused field's caret (`elements/input.md`: "Tern composes
IME input in its own hidden text area and places the composition window at the
focused field's caret").

For interactivity, widgets do not become focus owners:

> "Your program owns the keys: they reach a block's `key` handler or a TSP
> program's input, never a node. A `button` never takes focus ..."
> — <https://docs.stencil.so/tern/guides/design.md>

> "All of them leave the selection to your code. ... None of them takes focus,
> so keys never become events here: they reach your block's `key` handler, which
> moves the selection the same way."
> — <https://docs.stencil.so/tern/elements/lists.md>

> "rows never take focus; keys go to your program, which drives the table
> through props"
> — <https://docs.stencil.so/tern/elements/data.md>

So Tern has one caret/selection *renderer and hit-tester* for text, and one
keyboard focus target (the pane or a protocol-named field). Row "cursor" state
in a list/table is program state, not a focusable widget. The terminal grid's
cursor is likewise Tern's: the docs' Copy table notes "On Apple keyboards ⌘C is
also taken natively by the grid and text fields" (`reference/actions.md`), and
`scripts/terminal.md` reports `focused.selection` as selected terminal text with
"no top-level scroll-position or clipboard field". Who owns the shell's cursor
cell is not stated in one sentence, but the pane draws it, so it is Tern's
(inference; consistent with "the cursor ... go[es] through that layout").

### 2.6 The replica constraint

The lens claim is data, not code, because every copy of a pane must decide
identically:

> "Every replica of a pane runs the same terminal on the same bytes: the daemon,
> each window showing the pane, the iOS app and the web client. Each must divert
> the same commands into the same blocks, but only the host runs your Lua. So the
> claim is decided by data every replica has (the manifest's globs, sent to
> windows in the plugin catalog) before any Lua runs. That is why `open` cannot
> decline a command: by the time it runs, the block exists everywhere."
> — <https://docs.stencil.so/tern/guides/lenses.md>

The view cannot ride the pane stream:

> "The view cannot travel in the pane's output either: that stream is the
> shell's, kept raw in the block and shared by every replica. So the host feeds
> the captured lines to the plugin's worker, and sends the views it produces to
> every replica as separate messages, at most once per 250 ms per block while
> the command runs and once when it finishes."
> — <https://docs.stencil.so/tern/concepts/architecture.md>

And the lens's state must be a pure function of durable block data:

> "**State must be derivable from `run` and the lines.** Anything else, such as
> data a process fetched or a value read from the clock, comes back different or
> not at all."
> — <https://docs.stencil.so/tern/guides/lenses.md>

> "**Choices made by earlier events are lost.** ... Keep such choices small or
> make each event carry the whole choice (`sort=name`, not `toggle_sort`)."
> — <https://docs.stencil.so/tern/guides/lenses.md>

> "**`open`, `line` and `finish` can run again.** Don't toast, write files or
> start processes from them."
> — <https://docs.stencil.so/tern/guides/lenses.md>

The web tab makes the constraint concrete: it runs no Lua and still "opens the
same lens blocks as every other replica" from the host's catalog
(`https://docs.stencil.so/tern/concepts/support-matrix.md`).

Constraints this imposes on a lens design:

1. Claiming must be a pure predicate over data every replica has. No host code
   may decide whether a block exists.
2. Once claimed, the block and its raw output exist everywhere. A lens cannot
   "return nil to unclaim"; `nil` only means "show raw" (`guides/lenses.md`:
   "`nil` leaves the block showing the raw output, as a finished block"). Narrow
   the globs instead.
3. The raw byte stream is shared and canonical; the view is a separate,
   replaceable message. Copy and selection must not depend on whether a view has
   arrived.
4. View state must be rebuildable from command + raw + width + exit status. Any
   UI-only state (folds, hover) is Tern's, any semantic choice is the program's
   and must be carried in events (`elements/data.md`: "The selection is yours:
   send the row's id back as `selected`").
5. View updates may lag (250 ms) and may be absent; the raw block must stand on
   its own.

---

## 3. Natcatty's current model

### 3.1 The flow is four heterogeneous bands, not one document

`appview.Pane` builds one `ui.Scroll` and then, in order: startup rows, for each
finished block a captured prompt band followed by the block body, and finally
the live cell grid (`ui/terminal/appview/pane.go:349-426`). The live grid is the
last child (`:426`). Each band is produced by a different renderer:

- startup rows: `renderStartup`, painted rows with their own pointer handler
  (`pane.go:503-545`), sharing `hooks.Selection`;
- prompt rows: `renderCommandPrompt`, captured `[][]ui.Span` painted by
  `gridRow` with no input handler (`pane.go:547-580`);
- block body: `blockview.RenderCommandWithSelection` (`pane.go:419-423`), either
  a raw/cell `ui.Column(...).Selectable()` or a lens body;
- live rows: `Live`, with a hand-written `appview.Selection` cell range
  (`pane.go:737`, `:1118-1136`).

There is no shared row model and no shared selection coordinate space. This is
the root of symptom 1.

### 3.2 Why selection cannot cross commands

Six independent mechanisms enforce the boundary:

1. **Each block body is its own MyGo `Selectable` container.** Raw output:
   `ui.Column(...).Selectable()` in `renderRaw`
   (`ui/terminal/blockview/blockview.go:550-552`). A command no lens claimed:
   the same in `renderCell` (`blockview.go:565-567`). A lens body: the whole
   tree is wrapped in `ui.Column(c).Selectable()` in `renderSelectable`
   (`ui/terminal/lensview/lensview.go:125-152`, especially `:133`). MyGo's own
   documentation is explicit: "On a container, its Text and RichText descendants
   share one selection. ... Nested Selectable containers have independent
   selections" (`mygo@v0.10.0/ui/textinput.go:533-537`). A drag belongs to one
   scope: `moveTextSelection` asks `textSelectionAt(t.scope, x, y)`
   (`ui/textselection.go:321-330`), and `textSelectionAt` only considers
   paragraphs whose `textScope` equals that scope (`:198-225`). A pointer
   outside the active container is clamped to the nearest paragraph *of that
   container*; it can never enter another.

2. **Only one block scope may be active.** `outputselection.Frame` stores a
   single `scope`; `Track` sets it on pointer down and only that root's
   `SelectedTexts()` are read (`ui/terminal/outputselection/selection.go:11-24`,
   `:54-69`, `:76-101`). `Frame.Text()` concatenates the parts of that one root
   with newlines (`:27-39`). Block N and block N+1 have different roots, so even
   two adjacent blocks cannot form one selection.

3. **A press on a block clears the live screen's selection.** The Session's
   `Click` hook calls `s.liveSelection.Clear()` on every pointer down over a
   finished block or lens body (`ui/session/surface.go:1635-1643`). Pressing the
   flow clears the output scope first (`pane.go:284-289`). The two systems are
   mutually exclusive by construction.

4. **Prompt rows are not selectable at all.** `renderCommandPrompt` paints
   `ui.Span` rows directly (`pane.go:558-580`); it installs no `HandleInput` and
   never calls `Selection.pointer`. The prompt is neither part of the block's
   `Selectable` nor part of the live replay selection. This also explains why a
   selection cannot start on the prompt and continue into its command's output.

5. **Startup and live selections have separate handlers over disjoint row
   slices.** Startup's handler resolves `pointerCell(rows, ...)` and clamps the
   row to `end-1` (`pane.go:521-534`), so a drag cannot leave the startup band.
   Live's handler resolves over the live `lines` slice and adds `from`
   (`pane.go:1118-1123`), so it cannot reach above the live start. Both write
   the same `appview.Selection`, but neither can address rows outside its own
   band.

6. **MyGo's selection is per container, not per document.** Even if every block
   used the same Selectable parent, nested Selectable containers (Markdown and
   the raw cell inside a lens body, per the comment at
   `lensview.go:117-124`) have independent selections; a drag that starts in
   prose stops at a nested Markdown block. The code explicitly accepts this:
   "A nested `Selectable` (Markdown, the raw cell) keeps its own scope."

Consequence: with a 3-command transcript the user has at least five potential
selection universes — the startup band, each of the three block bodies (raw,
cell or lens), and the live grid — and more where a lens body nests its own
`Selectable` (Markdown, a raw cell). Prompt bands add none. No gesture spans
them.

### 3.3 Why copied text's format diverges from the program's output

Natcatty has no single canonical text. The same block contributes at least five
different byte strings depending on how it is copied:

**(a) The block's Copy button: `b.Raw` minus trailing newlines.**
`renderActions` reads `b.Raw` (or `PartialRaw` while running), does
`strings.TrimRight(text, "\n")`, and writes it (`blockview.go:384-397`).
`b.Raw` is not the program's byte stream and not the terminal screen:

- The tap captures output into a scratch screen at `cols`, joins soft-wrapped
  rows into logical lines, applies `\r` overwrites to their final state, and
  appends them to the store (`application/lens/vt/tap.go:198-207`;
  `application/lens/vt/rows.go:7-27`). `drain` does call `store.AddLine` with
  `Line.Styled` (the same line with SGR escapes), but `store.Append` receives
  only `ln.Text + "\n"` (`tap.go:200-206`; `model.go:18-26`).
- `Store.End` for a non-binary block sets
  `s.cur.Raw = StripANSI(string(s.curRaw))`
  (`application/lens/model/model.go:609-636`, especially `:627`); a binary
  block instead keeps `rawBytes` and formats them on the first `Raw` access
  (`:64-68`, `:357-366`).
- So `Raw` has no ANSI colors, no capture width, no screen-row identity, and no
  soft-wrap boundaries. It is logical lines joined with `\n`. `Line.Styled`
  held the escapes while the lens ran, but the block's `Raw` never sees them.

**(b) The raw view's text, copied through MyGo's selection.**
`renderRaw` splits that string on `\n` and draws one `ui.Text` per logical line
(`blockview.go:539-553`, `:660-686`). Each line wraps at the current pane width
inside MyGo. MyGo's `SelectedText` is the paragraph text plus a rune range
(`mygo@v0.10.0/ui/textinput.go:550-570`), and Copy slices that source
(`ui/textselection.go:342-383`), so selecting one visually wrapped row copies
the whole logical line. A blank line is drawn as the single space `" "`
(`blockview.go:624-642`), so copying a selection across blank lines inserts a
space per blank line rather than an empty line. MyGo joins selected paragraphs
with `\n` (`ui/textinput.go:535-537`, `ui/textselection.go:342-383`).

**(c) The lens view's text, copied through the lens body's Selectable.**
This copies rendered node text, not raw output: labels, table cells, detail
strings. MyGo joins every selected paragraph with a newline. Natcatty's table
renders every cell as its own `ui.Text` inside a row (`lensview.go:1172-1235`),
so selecting a table row copies one cell per line. Markdown's nested Selectable
has its own scope, so a selection crossing it is truncated or restarted. MyGo
does offer `CopyData` on a Selectable container
(`mygo@v0.10.0/ui/textinput.go:572-580`), which could give one block's local
selection canonical bytes, and MyGo's own Markdown renderer uses it
(`mygo@v0.10.0/ui/markdown/view.go:343`). Natcatty never calls it, so a lens
body has no per-node copy-format rule equivalent to Tern's `copy` action table;
the block bar's raw Copy is the only canonical path.

**(d) The live/startup cell selection.**
`appview.Selection` is a cell range over the replay
(`ui/terminal/appview/selection.go:11-28`). `selectionText` walks cells,
skips wide-rune continuation cells, writes a space for an empty cell, trims
trailing spaces per row, and trims trailing newlines
(`selection.go:267-305`). For startup and live rows this is close to a terminal
copy; but the live replay's prompt row is included while a finished command's
captured prompt band is not in the same grid.

**(e) At least five Copy entry points select among these.**
Keyboard Copy on the live input box first asks `hooks.output.Text()` (the active
block/lens `SelectedTexts`) and only falls back to the cell selection
(`pane.go:1048-1058`). The live context menu offers only the cell selection
(`pane.go:699-724`, `ui/session/terminal_menu.go:20-40`). Text views prepend
MyGo's own Copy/Select All items over their Selectable
(`blockview.go:644-658`, `lensview.go:137-143`), which copy rendered paragraphs.
The block bar's Copy copies `Raw`. The Session menu's Copy item is a fifth
action wired independently (`ui/session/menu.go:121-139`).

So "Copy" means different bytes depending on where the pointer is, which frame
holds focus, and which menu was used. Pasting those bytes sends them through
the correct pty encoding, but the text itself may be logical lines, visual rows,
spaces-for-blanks, rendered table cells, or a subset of the output. That is the
exact symptom "Copy&Paste 格式与输入不一致".

Paste itself is not the broken side: the Lens flow intercepts the Edit-menu
paste and paste chords and calls `requestPaste` / `terminal.Paste`
(`ui/session/surface.go:1711-1731`, `:1890-1896`), which uses
`vt.EncodePaste(text, bracketed)` and mode-2004 detection
(`ui/terminal/paste.go:22-30`, `:106-141`). The pty receives valid bracketed
paste. The inconsistency enters before the clipboard write.

Tern's contrast is exact: one block node has one raw child, the block's Copy
reads it "as a terminal of the capture's width shows it" (`elements/work.md`),
and ansi selection copy uses "a line break ending each output line and blank
cells past a line's text left out" (`elements/text.md`).
The canonical string is a property of the block, not of the widget that happens
to receive the gesture.

### 3.4 Why carets and selections are hand-drawn and hand-managed

There are at least nine independent caret/selection/focus mechanisms:

1. **The live grid cursor.** `renderCursor` paints an absolutely positioned
   `ui.Box` at `CursorCol * cellWidth` (`pane.go:1257-1283`); the replay also
   reverses the cursor cell at rest, and `drawCursorAnimation` draws the
   four-corner moving cursor (`pane.go:1207-1210`, `:1359`;
   `docs/adr/0029-shared-terminal-cursor-animation.md:17-25`, `:44-64`). Blink
   timing lives in the renderer: the Pane asks for animation frames
   (`pane.go:750-752`) and `advanceCursorAnim` restarts the blink on a move or
   shape change (`pane.go:1323-1325`).
2. **A second cursor renderer in the native terminal view.** The plugin's view
   paints its own cursor and blink and has its own animation snapshot path
   (`ui/terminal/view.go:321-400`, `:496-557`). ADR 0029 documents that the app
   has "two cursor renderers" and that the animation state must live above the
   per-frame Pane (`docs/adr/0029-shared-terminal-cursor-animation.md:17-25`).
3. **The live screen's selection is hand-painted.** `SelectedLines` repaints
   cell spans with a selection background (`ui/terminal/appview/selection.go:218-245`);
   `selectionText` derives the bytes (`:267-305`).
4. **Block output selection is hand-painted again.** `outputselection.Scope.Highlight`
   shapes each paragraph, maps rune ranges to selection rectangles, and fills
   them itself (`ui/terminal/outputselection/selection.go:76-133`). It exists
   precisely because MyGo's selection only copies while focused: "MyGo's own
   paragraph selection cannot serve the live screen ... the live input box must
   hold it for typing" (as documented in `appview/selection.go:17-28`).
5. **MyGo Selectable draws its own selection** for raw blocks, cells and lens
   bodies (`textinput.go:533-550`), with per-container scopes.
6. **The lens filter is a focusable `ui.TextInput`** with its own caret,
   selection and focus ring (`lensview.go:1739-1755`); its text lives in a
   package-level `map[string]*string` (`:243-262`).
7. **Lens code blocks are a focusable read-only `editor.State`** with its own
   caret, selection, folds and wrapping; state is kept in a package-level map
   (`lensview.go:2040-2084`, `:3762-3810`).
8. **List/table row "cursors" are package global maps** (`selectGet`/`selectSet`,
   `lensview.go:220-241`), drawn manually with `selectedStyle`
   (`:1782-1802`, `:1188-1213`). Collapse and expansion state are two more maps
   (`:196-218`, `:3842-3864`).
9. **The Session manually journals focus** so the right element owns the
   caret: `focusPending`, `focusRetryFrames`, `focusEpoch`,
   `terminalLiveFocused`, `terminalOwnView`, plus the `Focus`/`Refocus`/
   `KeepFocus`/`Click`/`RestoreFocus` hooks and `notifyWindowFocus`
   (`ui/session/surface.go:404-444`, `:985-1027`, `:1578-1659`). Lens widgets
   that take focus force this machinery to keep re-requesting the terminal's
   focus.

Tern has one selection/caret renderer over its document layout and one focus
target; its list/table row selection is explicitly program state returned as a
prop, and its widgets "never take focus" (`elements/lists.md`,
`elements/data.md`). Natcatty instead lets each MyGo widget own its own caret and
selection and then coordinates them from outside.

---

## 4. Gap analysis

| Tern mechanism | Natcatty equivalent | Gap / consequence |
| --- | --- | --- |
| Pane = one scrollback document of grid-row runs + surface blocks (`protocol/surfaces.md`) | One `ui.Scroll` containing startup band, prompt band, per-block body, live grid (`appview/pane.go:349-426`) | No shared row/document model; each band has its own renderer and selection rules |
| Block anchored to one grid row, natural height, part of scrollback (`protocol/surfaces.md`) | Block is a flow element of arbitrary height; prompt rows are a separate painted band (`pane.go:547-580`) | No row mapping can address prompt + block + live rows in one coordinate space |
| Pane-level selection through the composed layout (`protocol/surfaces.md`) | Live cell `Selection` (`appview/selection.go`), per-container MyGo Selectable, `outputselection` one-scope tracker | Disjoint selection systems; cross-command selection impossible |
| Copy derives from node kind; a block's Copy reads its raw child (`protocol/input.md`, `elements/work.md`) | Block Copy from `b.Raw` (StripANSI logical lines, trailing-newline trim); view Copy from MyGo paragraphs; live Copy from cells | Same block yields different bytes by path; no canonical text |
| Raw is an `ansi` node with captured bytes at capture width (`elements/work.md`) | `Raw string` rebuilt from screen through logical lines, ANSI stripped, width discarded (`model.go:56-95`, `:626-628`; `vt/tap.go:198-207`) | Copy cannot reproduce colors, wrapping or screen-row structure; rehydration impossible |
| Raw/View are two children of one block; only one mounted (`elements/work.md`) | `Block.Native` + `Block.Mode`/`EffectiveView`; separate raw/cell/lens render branches (`model.go:159-191`, `blockview.go:70-76`) | No single node owns both; copy and selection cannot switch source with the view |
| Lens widgets never take focus; row selection is program state (`elements/lists.md`, `elements/data.md`) | Filter is `ui.TextInput`; code is `editor.View`; row selection lives in package globals (`lensview.go:1739-1802`, `:2040-2084`, `:220-241`) | Focus leaves the terminal, each widget has its own caret; state is not derivable from lens state |
| One caret/selection renderer and one focus op for text (`protocol/input.md`, `protocol/documents.md`) | Manual cell cursor overlay + cursoranim + two terminal renderers + MyGo widget carets + focus journal (`pane.go:1207-1210`, `:1257-1283`; `view.go:321-400`; `surface.go:404-444`) | Every new pane of text needs a new caret implementation |
| Paste is pty input, bracketed; the app-read path is a paste event with mode 5522 (`protocol/input.md`) | `requestPaste` → `terminal.Paste` → `vt.EncodePaste` (`surface.go:1711-1731`; `paste.go:106-141`) | Parity: paste encoding is not the gap; the copied text is |
| Declarative claim data shared by replicas; `open` cannot decline (`concepts/architecture.md`, `guides/lenses.md`) | Go `Definition.Match` + `Lookup`, decided in-process (`lens/lens.go:64-101`, `lens/engine.go:79-138`); `Open` errors mean raw | Adequate for a single process; not portable to a daemon/replica design without moving claims into shared data |
| Lens state rehydrated from cmd + raw + width + exit (`guides/lenses.md`, `concepts/lifecycle.md`) | `Block.State any` and `Block.Native` held in memory; `Engine.Event` reuses them (`engine.go:377-393`) | View is canonical and stateful; a lost state or a new renderer cannot rebuild deterministically |
| View is a projection sent out of band; raw is shared and stable (`concepts/architecture.md`) | View tree is stored on the block and rebuilt per event; raw is a lossy string | Resize/re-render can change copy and view independently; no guarantee view corresponds to raw |

---

## 5. What adopting Tern's shape would mean in Natcatty

### 5.1 The target shape

**One transcript model.** Introduce a `Transcript` (name illustrative) owned by
the Session/Surface, not by the render tree. It is an ordered list of segments
with stable identities:

- startup rows (grid cells),
- per finished block: prompt rows (grid cells) plus block body,
- live grid rows (grid cells).

Each segment exposes a row count, a row/cell accessor, and a canonical text
projection. For raw output the canonical text is the program's output as a
terminal of the capture width shows it, not `StripANSI(logical lines)`. That
means storing either the ANSI bytes plus capture width and re-running the ANSI
parser for copy, or a row model that keeps capture-width rows, `\r` final state,
soft-wrap flags, SGR and links. `model.Line.Styled` already carries the escapes
per line (`application/lens/model/model.go:18-26`), but the raw view and Copy do
not use it; the model needs to retain the equivalent of Tern's `ansi` child.

**One selection coordinate space and owner.** A selection is
`(segment, row, column)` anchor/caret in transcript coordinates, owned by the
Surface (the same place `liveSelection` lives today,
`ui/session/surface.go:346-353`), not by any MyGo container. Hit-testing is done
by the transcript renderers: each row reports where it was laid out (or the
transcript owns a row index built during layout). Highlighting is drawn by each
row renderer from the global range, exactly as `appview.SelectedLines` already
does for live rows (`appview/selection.go:218-245`). Copy is one function over
the transcript:

- canonical raw for a block body, at capture width;
- cell text for prompt/startup/live rows, with per-row trailing blanks omitted
  and a line break ending each output row, matching Tern's ansi rule;
- no rendered lens-widget text in the canonical copy path.

**View as projection.** `Block.Native` stays a view tree for display only. Lens
events rebuild it from the same command + raw lines, and Copy never reads it.
Native/Raw toggles which child is mounted, not which selection system is in
play. The block's own Copy button reads the same canonical bytes as a selection
that crosses it.

**One caret layer.** The live grid cursor and a transcript selection caret
should be drawn by one small package. `cursoranim` can remain the motion core
(ADR 0029 already centralizes it), but the caret's target geometry and the
selection's cell/row mapping must come from the transcript, not from two
renderers with independent arithmetic.

### 5.2 What is hard or not portable

**MyGo `Selectable` cannot be the transcript selection.** It is
per-container; nested containers have independent selections; and its Copy path
runs on the focused paragraph (`mygo@v0.10.0/ui/textinput.go:533-550`,
`ui/input.go:1482-1502`, `ui/textselection.go:321-330`). The live input box must
keep keyboard focus for typing (the reason `appview.Selection` exists:
`appview/selection.go:17-28`), so a whole-transcript `Selectable` would either
steal focus or be invisible/un-copyable. Do not build the redesign on
`Selectable`; keep a custom pointer-driven selection and handle Copy before
`InputBytes` (`pane.go:1048-1058`). There is one useful escape hatch:
`Selectable().CopyData` can give one focused container canonical clipboard
bytes (`mygo@v0.10.0/ui/textinput.go:572-580`). That is a good local fix for a
single block, but it does not span containers or survive the live input holding
focus. The `outputselection` package this repo used was a workaround for this
constraint, not a foundation: it knew one root and read only that root's
parts. It has been removed; see 5.4.

**MyGo exposes no queryable layout for arbitrary widgets.** The transcript
needs a row index to map a pointer to `(segment,row,col)`. Raw rows, prompt rows
and live rows are plain text rows and can be indexed. A native lens view is an
arbitrary MyGo tree; its internal table cells, wrapped code and Markdown have no
public row model after layout. Cross-command selection through a native view
therefore has two honest options:

1. Keep the transcript selection over the *canonical text* of the block (raw
   rows), and let the native view keep only a local, explicitly non-transcript
   selection. Then a drag across a native block highlights/selects raw rows, not
   the rendered table. Tern's docs do not specify what selection copies when the
   selected surface is a native view; the block's Copy is raw
   (`elements/work.md`), so this is defensible, but it is a UX choice.
2. Give each native view a row-mapped "text projection" and make its renderer
   paint global selection ranges itself. That requires rendering lens views as
   text rows or adding a layout-to-text map to every lens widget. This is the
   expensive option and should be scoped to the widgets that matter (tables,
   code, Markdown).

**MyGo widgets own text and focus.** Tern can have "program owns text, Tern owns
caret/selection" because its surface protocol carries `text` and `cursor` props
(`elements/input.md`, `protocol/input.md`). MyGo's `editor`/`TextInput` own both
the text and the caret/selection, and take keyboard focus. To get Tern's single
caret layer, read-only lens widgets must stop being focusable editors: draw them
as text (or as a custom read-only view) and let the pane's key handler drive any
editing/filter state, returning the state as props. That is a real feature
change for the lens filter and code folding, not a pure refactor.

**Tern's replica rule is not needed today, but its discipline is.** Natcatty is
a single-process Go app; there is no daemon/window/iOS/web fan-out deciding
lens claims independently. Go `Match` at runtime is acceptable. The parts worth
importing are the invariants: raw is canonical, view is replaceable, state is
derivable. If Natcatty later adds a remote/daemon mirror, claims must move from
Go predicates to shared data, and views must be rebuildable from raw; designing
for that now is cheap, retrofitting it later is not.

**Tern's anchor-row layout is not directly portable.** Tern's surfaces take one
grid row in the pane's arithmetic and natural height for content
(`protocol/surfaces.md`). Natcatty's blocks are ordinary flow elements in a
`ui.Scroll`. You can emulate the *effect* with a transcript row index, but you
do not get Tern's "nodes deep in scrollback can change without moving a grid
row" property for free; MyGo lays out the flow every frame. That property is
what makes Tern's selection stable under streaming output and block updates.
Natcatty must invalidate/remap selection on structural change instead.

**Tern's 250 ms view cadence and out-of-band view transport are not applicable**
in a single process; a lens view can be rebuilt synchronously. But the
separation of raw from view still buys the copy/selection correctness.

### 5.3 A plausible migration order

1. **Make raw canonical and width-aware.** Retain, on `model.Block`, the styled
   line text (or the filtered pty bytes) plus the capture width. Today
   `Append` receives only `ln.Text` (`tap.go:200-206`) and `End` stores
   `StripANSI(curRaw)` for a non-binary block (`model.go:627`), so escapes and
   width are gone even though `Line.Styled` had them during capture. Add a
   `RawText(width)`/row accessor that yields Tern-style raw text. Route the
   block Copy button and every transcript copy through it, and use
   `Selectable().CopyData` to carry it out of a block-local selection. This
   alone makes Copy-vs-input consistent for raw blocks.
2. **Build the transcript row index.** Extract the existing bands from
   `appview.Pane` into a `Transcript` that enumerates rows and knows each row's
   segment, text, and cell map. Reuse `gridRow`/`outputRows` as renderers.
3. **Move selection up.** Replace `appview.Selection` plus `outputselection` plus
   per-block `Selectable` with one `TranscriptSelection` owned by `Surface`.
   Press/drag/release, double/triple/Shift-click, Copy, Select All and context
   menu all read it. Keep the live input focused; handle Copy before
   `InputBytes`.
4. **Make lens bodies projections.** Stop wrapping lens bodies in `Selectable`
   for transcript copy; render them with `Unselectable` (MyGo:
   `mygo@v0.10.0/ui/textinput.go:585-591`) or a clearly local scope. Move list
   `selected`, filter text, collapse and code-fold state into the lens state so
   the view is a function of state; drop the package-global maps or make them
   presentation-only caches keyed by lens node ids. This also matches Tern's
   "selection is yours; send it back as `selected`" rule.
5. **Unify the caret.** Feed the transcript selection caret and the live cursor
   from one geometry source; keep `cursoranim` as the motion core, but remove the
   second independent overlay arithmetic where it is only re-deriving cells.

Steps 1 and 3 deliver the two visible symptoms (copy format, cross-command
selection). Step 4 is the architectural one: it removes the per-widget focus and
selection universes that make symptom 3 recur.

### 5.4 What this branch implements

- Steps 1 and 2 are in: `Store.RawText`/`RawLines` are canonical at capture
  width, every copy path (block button, raw/cell drag, native body menu, live
  menu, Copy chord) reads them, and `ui/terminal/transcript` is the one
  selection over startup rows, prompt bands and finished output.
- Step 3 is in: the live screen is the document's last band. Its rows are
  registered every frame with `AddCells` (cell-accurate, screen width, keyed by
  screen and replay row), the live box feeds the same `Transcript.Pointer`,
  live rows paint the transcript's `Cells` highlight in `gridRow`, and the live
  menu's Copy/Select All read the transcript. A drag now crosses history and
  the live prompt in either direction. `appview.Selection` survives only for a
  bare Pane built without a transcript (appview tests, standalone callers).
- Row identity is the document's, not a frame's: Startup and Live keys name the
  absolute replay row (`CursorReplayRow` coordinates, dropped rows included),
  so the replay cap sliding under a selection does not rename the rows still
  shown. `Commit` keeps a selection whose endpoints left the frame while its
  owner (block, replay band, screen) still draws rows, and `Text` falls back to
  the last text the selection resolved to. A selection made while a command
  runs is carried onto the block that replaces its live rows: the flow records
  the prompt run's absolute replay row at OSC 133;C (`PromptAnchor`), and
  `Selection.CarryLive` maps the live prompt/output rows to the block's Prompt
  and Output keys only where the live text equals the captured row, so a
  repainting program or a wrapped live row is never re-homed onto a line it did
  not show (`TestLiveSelectionFollowsItsCommandIntoTheBlock`).
- Step 4 is in for lens bodies: they render without a `Selectable` scope or an
  `outputselection` frame, Markdown is built with `ShareSelection`, and the
  diagnostic/ANSI/table `Selectable` islands were removed, so a drag inside a
  projection selects canonical rows. A native body registers its canonical
  lines as whole-row units (`AddRegion`) and paints selection bands with
  `DrawOver`; its menu prefers the transcript's actions when a selection
  exists, and the block's raw Copy otherwise. The collapse/filter/selection
  maps remain presentation caches keyed by block scope and node content, which
  the note above allows.
- Projection rows are exact where the view can report its layout. Two shapes
  fill `lensview.LineBands`: the code editor records each line's top and
  height (`editor.State.LineTop`, soft wraps and folds included), and the ANSI
  mini terminal records each screen row's own element, so a row's band is the
  box it really drew in (the view's padding belongs to no row). The block uses
  those bands for the canonical lines whose text the surface drew instead of
  splitting the view's height by line count
  (`TestNativeCodeRowsFollowTheWidgetsWrappedLines`,
  `TestNativeANSIRowsUseTheRowsOwnBoxes`).
- Source line ranges carry the exact mapping into transformed views.
  `lens.Src{From, To}` names canonical output lines (0-based, half-open) on
  `Item`, `TreeNode`, `Table` (`RowSrc` parallel to `Rows`, plus `HeadSrc`)
  and `Markdown`. The tap gives every line it feeds a lens its canonical index
  (`model.Line.Index`): the drained rows of a command are the canonical lines,
  shifted by one when the first row is the empty row the prompt's break left,
  which `CanonicalText` cuts — so the index names the same line `RawLines`
  returns and Copy reads (`TestTapIndexesLinesAgainstTheCanonicalText`).
  `lensview` records the element every sourced node drew (`LineBands.SourceRows`);
  the block maps a range's lines onto that element's box (one line is the
  element's own box, a longer range divides it evenly, and elements that name
  the same line merge, so a directory covers all its entries). A line surface's
  own bands still win over a source range for the lines it draws.
  `files.ls`, `git.status`, `search.grep`, `git.branch`, `git.remote`,
  `docker.table`, `sys.ps`, `sys.df` and the generic table viewers
  (`view.table`/`view.sql`, where a rule or footer is not a row) name their
  ranges as the reference implementations; a lens that does not name them
  keeps the linear fallback
  (`TestNativeListRowsFollowTheirSourceLines`,
  `TestNativeTableRowsFollowTheirSourceLines`,
  `TestBandsRecordSourcedNodes`, `TestFilesLSSourceLinesNameEachRowsOutputLine`,
  `TestGitStatusTreeNamesEachEntrysLine`,
  `TestGrepCountRowsKeepTheirOutputLines`,
  `TestViewTableRowsKeepTheirOutputLines`,
  `TestDockerTableRowsKeepTheirOutputLines`,
  `TestSysPSRowsKeepTheirOutputLines`,
  `TestSysDFRowsKeepTheirOutputLines`,
  `TestGitBranchRowsKeepTheirOutputLines`,
  `TestGitRemoteRowsKeepTheirOutputLines`). A Markdown document still lays its
  own text out as one surface, so its range only clamps the linear division to
  the document's box, not to a rendered block.
- Step 5 is partial: one `cursorRect` feeds both the static cursor and the
  animation target, and selection highlight now comes from the one transcript
  in every band. The read-only code editor is a projection, not an input: it is
  built with `IgnoreInput` (`lensview.go`, `renderCode`), so a press, the wheel
  and focus reach the pane and its transcript instead of starting the editor's
  own selection or drawing its own blinking caret — a drag over a code block
  now selects canonical rows (`TestNativeCodeRowsFollowTheWidgetsWrappedLines`).
  The filter field remains a real input and keeps its caret, as an input must;
  making it program-owned is the lens-API change in open question 7.

---

## 6. Open questions and risks

1. **What does Tern copy when the selection crosses a native lens view?**
   Settled for this branch: copy is Tern's block rule — the canonical raw
   output lines (`elements/work.md`) — so a selection anywhere, rendered table
   cells included, puts those bytes on the clipboard, exactly as the block's
   Copy button does. Tern's per-node copy (`md` source, `code`/`ansi`/`text`
   raw, a block's raw output) belongs to its node widgets; Natcatty has one
   transcript selection, so there is no second rule to reach. The source ranges
   make each rendered row stand for its output line(s) without changing what
   those lines copy.
2. **Are prompts part of a Tern selection?** The layout sentence
   (`protocol/surfaces.md`) implies grid rows, prompts included, are selectable.
   Tern may have semantic exclusions not documented. Natcatty currently excludes
   historical prompts; a redesign must choose whether "select all" includes
   `$` prompts and echoed commands.
3. **Logical vs visual lines in copy.** Tern's raw block copy is "as a terminal
   of the capture's width shows it" (`elements/work.md`), while its lens `line`
   input joins soft-wrapped rows (`guides/lenses.md`). Copy of a *narrower*
   current block is therefore capture-width text, not current-width text.
   Natcatty must pick the same rule or document a different one; today it
   accidentally uses logical lines for the Copy button and visual rows for
   drag-selection.
4. **Selection invalidation under streaming output.** Tern's scrollback document
   and anchor rows give selection stable coordinates while output arrives
   (`protocol/operations.md`: long content is virtualized but addressable by
   id). Natcatty rebuilds the flow every frame and crops the live replay at
   `from` (`pane.go:815-850`); a row inserted above shifts every selection cell
   unless the transcript owns row identities. The redesign must decide whether a
   selection stays on text (stable ids) or on screen cells (may move).
5. **Wide runes, combining marks, emoji and ZWJ.** Natcatty's live selection is
   careful about wide-rune continuation cells (`selection.go:267-305`), MyGo's
   paragraph selection works in runes, and `outputselection` converts rune spans
   to UTF-16 ranges (`selection.go:99-110`). A transcript selection needs one
   canonical cell/offset model across all three; getting it wrong reintroduces
   copy corruption.
6. **IME and copy while composing.** Tern places IME at the focused field's
   caret and holds typeahead (`protocol/input.md`, `elements/input.md`). A
   transcript selection over a pane whose live input is composing must not
   capture or clear the composition. Natcatty's `TextInputClient`
   (`ui/terminal/textclient.go:18-27`) is the only owner of composition today;
   unify carefully.
7. **Focusability of lens widgets.** Making filter/code non-focusable is the
   clean Tern shape but regresses direct editing unless keys are routed through
   the pane and the lens state owns the text. That is a lens-API change, not a
   UI-only one.
8. **Performance.** One selection over a very large transcript cannot linearly
   scan every paragraph per pointer move (MyGo's `textSelectionAt` scans
   `rt.texts`). Natcatty's raw view draws the complete text, not a virtualized
   excerpt: `rawLines` only splits `b.Raw` (`blockview.go:663-686`) and
   `renderRaw` builds one `ui.Text` per logical line. A transcript row index
   must keep hit-testing bounded, or the redesign will make large scrollback
   slower than the current block-local selection. ADR 0024 still describes a
   500-line `maxRawLines` cap, but no such identifier exists in the current
   branch; either the ADR or the code is stale, and the note should not rely on
   that cap.
9. **Mobile parity.** Tern's docs describe desktop pointer gestures; Natcatty's
   phone shell uses the same `appview.Pane` and the same `Selection` (ADR 0029:
   "The desktop and the phone share the same terminal view"). A transcript
   selection must define touch equivalents (long-press, handles) or the phone
   will diverge from the desktop, violating the repo's cross-platform rule.
10. **Retention and clearing.** `Store.Clear` resets block ids and epoch
    (`model.go:479-499`); the prompt capture maps are epoch-guarded
    (`ui/session/terminal_flow.go:463-475`). A transcript selection must drop
    with the epoch and with block removal, or it will copy the wrong run.

---

## 7. Sources

### Tern documentation (all fetched 2026-12-03)

- <https://docs.stencil.so/tern/protocol/surfaces.md> — pane = document;
  scrollback is part of it; anchor row; grid-row runs + surface blocks at natural
  height; "Selection, mouse reporting, links, find and the cursor all go through
  that layout"; command-lens blocks stay; prompt discards inline surfaces.
- <https://docs.stencil.so/tern/protocol/input.md> — keys as pty input, kitty
  keyboard protocol, bracketed paste; native editing, selection/undo, `edit` and
  `undo` events; IME; typeahead; copy action table ("a block's raw output");
  "Hover, scrolling, text selection ... are Tern's own"; paste for
  selection-reply as bracketed or mode 5522.
- <https://docs.stencil.so/tern/protocol/documents.md> — document/tree, text
  kinds, `focus` op owns caret and IME.
- <https://docs.stencil.so/tern/protocol/operations.md> — frame flow, retention,
  finished command blocks, restored panes' read-only command blocks in the
  scrollback.
- <https://docs.stencil.so/tern/elements/text.md> — `ansi` node wraps/reflows;
  selection gestures; copy takes "a line break ending each output line and blank
  cells past a line's text left out"; press elsewhere ends selection.
- <https://docs.stencil.so/tern/elements/work.md> — `block` kind: native and raw
  children, only one mounted; Copy copies raw output "as a terminal of the
  capture's width shows it"; Native/Raw per-block choice.
- <https://docs.stencil.so/tern/elements/input.md> — Tern draws text/caret/
  selection/decorations; caret is one beam; focus op; native editing and `edit`
  events; IME composition at the focused field's caret.
- <https://docs.stencil.so/tern/elements/lists.md> — lists leave selection to the
  program; none takes focus; keys reach the key handler.
- <https://docs.stencil.so/tern/elements/data.md> — tables: selection is yours,
  send `selected`/`picked`; rows never take focus.
- <https://docs.stencil.so/tern/guides/lenses.md> — command line parsing, match
  globs, claim order, declarative claims for replicas, raw/view split, "Copy
  still copies the raw text", line semantics, state/rehydration rules.
- <https://docs.stencil.so/tern/guides/blocks.md> — block is a pane; paste arrives
  as one `name = "paste"` key; program owns text; view/state/save.
- <https://docs.stencil.so/tern/guides/design.md> — program owns keys; button
  never takes focus; widgets and cursor rules.
- <https://docs.stencil.so/tern/concepts/architecture.md> — two halves; replicas;
  blocks are daemon panes; "Lenses: declarative claims, views out of band";
  ownership table; view separate from the pane's raw stream.
- <https://docs.stencil.so/tern/concepts/lifecycle.md> — lens rehydration; block
  keeps command line, cwd, raw output, width and exit status; manual rehydration
  re-runs handlers.
- <https://docs.stencil.so/tern/concepts/support-matrix.md> — web tab runs no
  Lua but opens the same lens blocks from the catalog.
- <https://docs.stencil.so/tern/scripts/terminal.md> — `copy` copies the focused
  pane's selection; `focused.selection` exposes selected terminal text.
- <https://docs.stencil.so/tern/reference/actions.md> — terminal `copy`/`paste`
  actions; "On Apple keyboards ⌘C is also taken natively by the grid and text
  fields"; ⌘V likewise.
- <https://docs.stencil.so/tern/reference/api-host.md> — `LensDef`, `LensRun`,
  `LensLine`, lens state/rehydration, block paste as one key.
- <https://docs.stencil.so/tern/reference/glossary.md> — definitions of block,
  lens, lens block, replica, claim, rehydration, surface.

### Natcatty code and docs

- `docs/adr/0021-live-terminal-cell-grid.md:3-12` — cell-grid pointer/selection/
  cursor arithmetic; `:67-80` — startup output in the same grid; shared terminal
  interactions across startup, prompts, live output, Raw and Lens blocks; Copy
  uses the active selection and selecting output keeps the shell typable.
- `docs/adr/0022-lens-views-scroll-with-the-terminal.md:3-10`, `:12-16` — lens
  views are flow content, one scroll; `:88-92` — raw was initially exempt.
- `docs/adr/0024-raw-output-scrolls-with-the-terminal.md:11-17`, `:26-34` — raw
  is flow content, one selectable document per block body.
- `docs/adr/0025-raw-view-carries-no-chrome.md:1-11` — raw shows only output.
- `docs/adr/0029-shared-terminal-cursor-animation.md:17-25`, `:44-64`, `:70-83` —
  two cursor renderers, one animation core; cursor column placement.
- `application/lens/model/model.go:18-26` — `Line.Text`/`Styled`/`Links`.
- `application/lens/model/model.go:56-95` — `Block` fields, `Raw`, `Native`,
  `State`, `Mode`, `Binary`.
- `application/lens/model/model.go:159-191` — `View`/`EffectiveView`.
- `application/lens/model/model.go:354-370` — `Store.Raw` on demand.
- `application/lens/model/model.go:479-499` — `Clear`, epoch.
- `application/lens/model/model.go:547-554` — `Append`.
- `application/lens/model/model.go:609-636` — `End`, `Raw = StripANSI(curRaw)`.
- `application/lens/vt/tap.go:158-162` — capture width joins soft-wrapped rows.
- `application/lens/vt/tap.go:198-207` — `drain` hands logical lines + `\n`.
- `application/lens/vt/tap.go:660-731` — OSC 133 C/D, block begin/end.
- `application/lens/vt/rows.go:7-27` — scratch screen, `\r`, soft wraps, style.
- `application/lens/lens/lens.go:30-40` — `Lens` interface, `View` nil = raw.
- `application/lens/lens/lens.go:64-101` — Go claim registry/lookup.
- `application/lens/lens/lens.go:168-267` — `IsSimple`, `Normalize`.
- `application/lens/lens/engine.go:79-138` — claim and open.
- `application/lens/lens/engine.go:174-206` — live view rebuild throttle.
- `application/lens/lens/engine.go:302-338` — finish/view.
- `application/lens/lens/engine.go:377-393` — events reuse stored state.
- `ui/terminal/blockview/blockview.go:13-17` — Copy copies raw output.
- `ui/terminal/blockview/blockview.go:70-76` — native view vs plain cells.
- `ui/terminal/blockview/blockview.go:384-397` — Copy button `b.Raw`, trim.
- `ui/terminal/blockview/blockview.go:539-553` — raw view is one `Selectable`
  column.
- `ui/terminal/blockview/blockview.go:558-568` — unclaimed command cells are
  another `Selectable` column.
- `ui/terminal/blockview/blockview.go:624-642` — blank row drawn as `" "`.
- `ui/terminal/blockview/blockview.go:644-658` — text-view context menu.
- `ui/terminal/blockview/blockview.go:660-686` — `rawLines` splits `b.Raw`.
- `ui/terminal/lensview/lensview.go:117-152` — whole lens body wrapped in
  `Selectable`; nested scopes keep their own.
- `ui/terminal/lensview/lensview.go:196-241` — collapse and row-selection global
  maps.
- `ui/terminal/lensview/lensview.go:243-262` — filter text global map.
- `ui/terminal/lensview/lensview.go:1168-1213` — table row selection map/drawing.
- `ui/terminal/lensview/lensview.go:1729-1802` — list/filter/row selection.
- `ui/terminal/lensview/lensview.go:2040-2084` — code editor rendering/clamp.
- `ui/terminal/lensview/lensview.go:3762-3810` — code editor state cache.
- `ui/terminal/lensview/lensview.go:3842-3864` — expansion state cache.
- `ui/terminal/outputselection/selection.go:11-39` — one scope, parts joined by
  newline.
- `ui/terminal/outputselection/selection.go:54-69` — scope set on pointer down;
  active root's `SelectedTexts`.
- `ui/terminal/outputselection/selection.go:76-133` — manual selection highlight.
- `ui/terminal/appview/selection.go:11-28` — cell selection, why MyGo selection
  cannot serve the live screen.
- `ui/terminal/appview/selection.go:61-92` — click/drag/double/triple/Shift.
- `ui/terminal/appview/selection.go:115-124` — Select All over the replay.
- `ui/terminal/appview/selection.go:218-245` — manual selection paint.
- `ui/terminal/appview/selection.go:247-305` — copy text derivation.
- `ui/terminal/appview/pane.go:277-289` — one outputselection state; pointer
  down clears it.
- `ui/terminal/appview/pane.go:349-426` — startup/prompt/blocks/live layout.
- `ui/terminal/appview/pane.go:503-545` — startup rows' own selection handler,
  clamped to startup end.
- `ui/terminal/appview/pane.go:558-580` — prompt rows painted with no selection
  handler.
- `ui/terminal/appview/pane.go:699-724` — live menu Copy/Select All.
- `ui/terminal/appview/pane.go:1005-1023` — live input focus.
- `ui/terminal/appview/pane.go:1048-1058` — keyboard Copy prefers output
  selection, falls back to cell selection.
- `ui/terminal/appview/pane.go:1118-1136` — live cell selection and Select All.
- `ui/terminal/appview/pane.go:1207-1210`, `:1257-1283`, `:1323-1325` — cursor
  animation call, manual cursor overlay, blink restart.
- `ui/session/surface.go:346-353` — `liveSelection`/`liveHover` owned by Surface.
- `ui/session/surface.go:404-444` — focus journal fields.
- `ui/session/surface.go:985-1027` — focus epoch/retry.
- `ui/session/surface.go:1578-1659` — focus hooks, `Click` clears live selection,
  restores terminal focus.
- `ui/session/surface.go:1711-1731` — paste chords/Edit-menu paste.
- `ui/session/surface.go:1890-1896` — `requestPaste` policy.
- `ui/session/terminal_flow.go:81-90` — prompt row capture per block.
- `ui/session/terminal_flow.go:419-432` — prompt capture recording.
- `ui/session/terminal_flow.go:463-475` — prompt rows epoch guard.
- `ui/session/menu.go:121-139` — Session menu Copy/Paste/Select All.
- `ui/session/terminal_menu.go:20-40`, `:54-60` — live vs text-view menu Copy.
- `ui/terminal/paste.go:22-30`, `:106-141` — bracketed paste / mode 5522.
- `ui/terminal/textclient.go:18-27` — read-only grid snapshot / IME client.
- `ui/terminal/textclient.go:106-117` — caret from the emulator cursor.
- `ui/terminal/view.go:321-400` — native view cursor snapshot.
- `ui/terminal/view.go:936-961` — native selection menu Copy.
- `ui/terminal/view.go:1416-1447` — native paste path.

### MyGo v0.10.0

- `/Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/textinput.go:533-550`
  — `Selectable`: one selection per container; copy joins paragraphs with
  newlines; nested Selectable containers are independent; controls keep their
  own interaction.
- `.../ui/textinput.go:550-570` — `SelectedText`, `SelectedTexts` as of the last
  frame.
- `.../ui/textinput.go:572-580` — `CopyData`, the per-container clipboard-data
  override.
- `.../ui/textinput.go:585-591` — `Unselectable`.
- `.../ui/markdown/view.go:343` — MyGo's own Markdown renderer installs a
  `CopyData` override.
- `.../ui/textselection.go:198-225` — hit-test constrained to the selection
  scope.
- `.../ui/textselection.go:277-306` — a press starts a selection in one scope
  and takes focus.
- `.../ui/textselection.go:321-330` — drag stays in `t.scope`.
- `.../ui/textselection.go:342-428` — Copy/Select All on the focused state;
  selected paragraphs joined with `\n`; `selectedTexts` returns the parts.
- `.../ui/input.go:1482-1502` — edit commands (Copy) act on the focused
  selectable state.
