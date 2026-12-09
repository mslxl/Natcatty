package sessionui

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/internal/nct/dialog"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
)

// ScriptDialogHost bridges a blocking nct.dialog host call and the shell. The
// runtime calls ShowDialog from its host-call goroutine and blocks until the
// user answers or the run stops; the UI reads Current on the UI thread and
// calls Answer. Only one dialog is shown at a time; a second run's dialog
// queues behind it.
type ScriptDialogHost struct {
	mu              sync.Mutex
	queue           []*scriptDialogRequest
	redraw          func()
	windowAvailable func() bool
}

// ScriptDialogOption customizes a ScriptDialogHost.
type ScriptDialogOption func(*ScriptDialogHost)

// WithScriptDialogRedrawRequest sets the function called when a dialog is
// queued, answered, or removed. The app wires it to the main window's
// Invalidate.
func WithScriptDialogRedrawRequest(fn func()) ScriptDialogOption {
	return func(h *ScriptDialogHost) { h.redraw = fn }
}

// WithScriptDialogWindow reports whether a window can show a dialog. A false
// answer lets the runtime return the upstream no-renderer defaults without
// blocking.
func WithScriptDialogWindow(available func() bool) ScriptDialogOption {
	return func(h *ScriptDialogHost) { h.windowAvailable = available }
}

// NewScriptDialogHost returns an empty dialog queue.
func NewScriptDialogHost(opts ...ScriptDialogOption) *ScriptDialogHost {
	host := &ScriptDialogHost{}
	for _, opt := range opts {
		opt(host)
	}
	return host
}

// scriptDialogRequest is one queued dialog and its editable form state.
type scriptDialogRequest struct {
	request dialog.Request
	answer  chan dialog.Answer
	prompt  *string
	text    map[string]*string
	checked map[string]*bool
	err     string
}

func newScriptDialogRequest(request dialog.Request) *scriptDialogRequest {
	pending := &scriptDialogRequest{
		request: request,
		answer:  make(chan dialog.Answer, 1),
		text:    map[string]*string{},
		checked: map[string]*bool{},
	}
	if request.Kind == dialog.KindPrompt {
		value := request.Default
		pending.prompt = &value
	}
	if request.Form == nil {
		return pending
	}
	for _, field := range request.Form.Fields {
		switch field.Type {
		case dialog.FieldCheckbox:
			value := false
			if fallback, ok := field.Default.(bool); ok {
				value = fallback
			}
			pending.checked[field.Name] = &value
		case dialog.FieldSelect, dialog.FieldRadio:
			value, _ := field.Default.(string)
			if value == "" {
				value = firstEnabledValue(field.Options)
			}
			pending.text[field.Name] = &value
		case dialog.FieldNumber:
			value := ""
			if number, ok := field.Default.(float64); ok {
				value = strconv.FormatFloat(number, 'f', -1, 64)
			}
			pending.text[field.Name] = &value
		case dialog.FieldTextarea:
			value, _ := field.Default.(string)
			pending.text[field.Name] = &value
		}
	}
	return pending
}

func firstEnabledValue(options []dialog.Option) string {
	for _, option := range options {
		if !option.Disabled {
			return option.Value
		}
	}
	return ""
}

func optionLabel(option dialog.Option) string {
	if option.Label != "" {
		return option.Label
	}
	return option.Value
}

// ShowDialog queues request and blocks until the user answers or ctx ends.
func (h *ScriptDialogHost) ShowDialog(ctx context.Context, request dialog.Request) (dialog.Answer, error) {
	if h.windowAvailable != nil && !h.windowAvailable() {
		return dialog.Answer{}, dialog.ErrNoWindow
	}
	pending := newScriptDialogRequest(request)
	h.mu.Lock()
	h.queue = append(h.queue, pending)
	h.mu.Unlock()
	h.requestRedraw()

	select {
	case answer := <-pending.answer:
		return answer, nil
	case <-ctx.Done():
		h.remove(pending)
		return dialog.Answer{}, ctx.Err()
	}
}

func (h *ScriptDialogHost) current() *scriptDialogRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.queue) == 0 {
		return nil
	}
	return h.queue[0]
}

func (h *ScriptDialogHost) remove(pending *scriptDialogRequest) {
	h.mu.Lock()
	for index, queued := range h.queue {
		if queued == pending {
			h.queue = append(h.queue[:index], h.queue[index+1:]...)
			break
		}
	}
	h.mu.Unlock()
	h.requestRedraw()
}

func (h *ScriptDialogHost) finish(pending *scriptDialogRequest, answer dialog.Answer) {
	h.remove(pending)
	select {
	case pending.answer <- answer:
	default:
	}
}

func (h *ScriptDialogHost) requestRedraw() {
	if h.redraw != nil {
		h.redraw()
	}
}

// ScriptDialogView renders the front queued script dialog as a modal.
func ScriptDialogView(h *ScriptDialogHost) func(*ui.Context) {
	return func(c *ui.Context) {
		pending := h.current()
		if pending == nil {
			return
		}
		request := pending.request
		theme := c.Theme()
		m := locales.In(c.Locale())
		title := m.ScriptDialogTitle()
		if request.Kind == dialog.KindWaitTimeout {
			title = m.ScriptDialogWaitTimeoutTitle()
		}
		if request.Form != nil && request.Form.Title != "" {
			title = request.Form.Title
		}
		message := request.Message
		if request.Form != nil && request.Form.Message != "" {
			message = request.Form.Message
		}

		open := true
		kit.DialogWith(c, &open, kit.DialogOptions{Role: kit.DialogSheet, Label: title}, func() {
			ui.Column(c).Width(480).Padding(20).Gap(10).Background(theme.Surface).Children(func() {
				ui.Text(c, title).FontSize(kit.M(c).Font.Title).Bold().TextColor(theme.Text)
				if message != "" {
					ui.Text(c, message).TextColor(theme.TextMuted)
				}

				switch request.Kind {
				case dialog.KindPrompt:
					input := ui.TextInput(c, pending.prompt)
					if request.Sensitive {
						input = input.Password()
					}
					input.Width(440)
					if input.Submitted() {
						h.finish(pending, dialog.Answer{Confirmed: true, Text: *pending.prompt})
						c.Invalidate()
						return
					}
				case dialog.KindForm:
					renderFormFields(c, pending)
				}

				if pending.err != "" {
					ui.Text(c, pending.err).FontSize(kit.M(c).Font.Footnote).
						TextColor(uitheme.DangerText(theme))
				}

				cancelLabel := m.ScriptDialogCancel()
				submitLabel := m.ScriptDialogOK()
				if request.Kind == dialog.KindForm {
					submitLabel = m.ScriptDialogSubmit()
					if request.Form != nil {
						if request.Form.CancelLabel != "" {
							cancelLabel = request.Form.CancelLabel
						}
						if request.Form.SubmitLabel != "" {
							submitLabel = request.Form.SubmitLabel
						}
					}
				}

				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if request.Kind == dialog.KindWaitTimeout {
						if ui.Button(c, m.ScriptDialogAbort()).Clicked() {
							h.finish(pending, dialog.Answer{Text: "abort"})
							c.Invalidate()
						}
						if ui.Button(c, m.ScriptDialogSkip()).Clicked() {
							h.finish(pending, dialog.Answer{Text: "skip"})
							c.Invalidate()
						}
						if ui.PrimaryButton(c, m.ScriptDialogRetry()).AutoFocus().Clicked() {
							h.finish(pending, dialog.Answer{Text: "retry"})
							c.Invalidate()
						}
						return
					}
					if request.Kind != dialog.KindAlert {
						if ui.Button(c, cancelLabel).Clicked() {
							h.cancelFooter(pending)
							c.Invalidate()
						}
					}
					if ui.PrimaryButton(c, submitLabel).AutoFocus().Clicked() {
						h.answer(c, pending)
						c.Invalidate()
					}
				})
			})
		}, nil)
		if !open {
			h.dismiss(pending)
			c.Invalidate()
		}
	}
}

// cancelFooter handles the footer Cancel button. Upstream's confirm dialog
// resolves false from it; every other kind dismisses the request.
func (h *ScriptDialogHost) cancelFooter(pending *scriptDialogRequest) {
	if pending.request.Kind == dialog.KindConfirm {
		h.finish(pending, dialog.Answer{Confirmed: false})
		return
	}
	h.dismiss(pending)
}

// dismiss closes a dialog without an answer (X, Escape, or backdrop).
func (h *ScriptDialogHost) dismiss(pending *scriptDialogRequest) {
	h.finish(pending, dialog.Answer{Canceled: true})
}

// answer turns the current form state into the user's submission. A form that
// fails upstream's submit-time rules stays open with the error shown.
func (h *ScriptDialogHost) answer(c *ui.Context, pending *scriptDialogRequest) {
	switch pending.request.Kind {
	case dialog.KindAlert:
		h.finish(pending, dialog.Answer{Confirmed: true})
	case dialog.KindConfirm:
		h.finish(pending, dialog.Answer{Confirmed: true})
	case dialog.KindPrompt:
		h.finish(pending, dialog.Answer{Confirmed: true, Text: *pending.prompt})
	case dialog.KindForm:
		values := pending.submittedValues()
		applied, err := dialog.Apply(pending.request.Form, values)
		if err != nil {
			pending.err = err.Error()
			return
		}
		h.finish(pending, dialog.Answer{Confirmed: true, Values: applied})
	}
}

// submittedValues collects the visible fields in order, using the same
// visibility rule the runtime applies. Numbers travel as text and are
// normalized by dialog.Apply.
func (p *scriptDialogRequest) submittedValues() map[string]any {
	values := make(map[string]any, len(p.request.Form.Fields))
	for _, field := range p.request.Form.Fields {
		if !dialog.Visible(field, values) {
			continue
		}
		switch field.Type {
		case dialog.FieldCheckbox:
			values[field.Name] = *p.checked[field.Name]
		case dialog.FieldNumber:
			// Visibility rules compare a number field as a number, as the
			// upstream renderer does.
			values[field.Name] = numberValue(*p.text[field.Name])
		default:
			values[field.Name] = *p.text[field.Name]
		}
	}
	return values
}

// renderFormFields draws each visible field with its upstream type. The
// visibility map holds normalized values so it matches dialog.Apply.
func renderFormFields(c *ui.Context, pending *scriptDialogRequest) {
	theme := c.Theme()
	values := make(map[string]any, len(pending.request.Form.Fields))
	for _, field := range pending.request.Form.Fields {
		if !dialog.Visible(field, values) {
			continue
		}
		label := field.Label
		if label == "" {
			label = field.Name
		}
		switch field.Type {
		case dialog.FieldCheckbox:
			ui.Checkbox(c, pending.checked[field.Name], label)
			values[field.Name] = *pending.checked[field.Name]
		case dialog.FieldTextarea:
			ui.Text(c, label).FontSize(kit.M(c).Font.Caption).TextColor(theme.TextMuted)
			ui.TextArea(c, pending.text[field.Name]).Height(80)
			values[field.Name] = *pending.text[field.Name]
		case dialog.FieldNumber:
			ui.Text(c, label).FontSize(kit.M(c).Font.Caption).TextColor(theme.TextMuted)
			ui.DecimalInput(c, pending.text[field.Name],
				numberText(field.Min), numberText(field.Max), numberText(field.Step))
			values[field.Name] = numberValue(*pending.text[field.Name])
		case dialog.FieldSelect:
			ui.Text(c, label).FontSize(kit.M(c).Font.Caption).TextColor(theme.TextMuted)
			selected := pending.text[field.Name]
			selectParts := ui.SelectBase(c, selected)
			selectParts.Trigger.Padding(6, 10).Border(1, theme.Border).
				Radius(kit.M(c).Radius.Control).Background(theme.Surface).Children(func() {
				ui.Text(c, optionLabelFor(field.Options, *selected))
			})
			selectParts.Popup(func(panel ui.Element) {
				panel.Padding(4).Background(theme.Surface).Border(1, theme.Border)
				for _, option := range field.Options {
					if option.Disabled {
						continue
					}
					item := selectParts.Item(option.Value).Padding(4, 8)
					textColor := theme.Text
					if item.Highlighted() {
						item.Background(theme.Accent)
						textColor = theme.AccentText
					}
					item.Children(func() {
						ui.Text(c, optionLabel(option)).TextColor(textColor)
					})
				}
			})
			values[field.Name] = *selected
		case dialog.FieldRadio:
			ui.Text(c, label).FontSize(kit.M(c).Font.Caption).TextColor(theme.TextMuted)
			selected := pending.text[field.Name]
			ui.RadioGroup(c, func() {
				for _, option := range field.Options {
					ui.Radio(c, selected, option.Value, optionLabel(option)).
						Disabled(option.Disabled)
				}
			})
			values[field.Name] = *selected
		}
	}
}

func optionLabelFor(options []dialog.Option, value string) string {
	for _, option := range options {
		if option.Value == value {
			return optionLabel(option)
		}
	}
	return value
}

func numberText(value *float64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(*value, 'f', -1, 64)
}

func numberValue(text string) any {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return text
	}
	number, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return trimmed
	}
	return number
}
