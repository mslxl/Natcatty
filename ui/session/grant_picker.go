package sessionui

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
)

// GrantPickerHost describes one saved Host the host-rendered picker displays
// so the user can choose by label and address instead of typing an opaque id.
type GrantPickerHost struct {
	ID       string
	Label    string
	Detail   string
	Protocol string
	Group    string
}

// defaultPickerTimeout matches the plugin service consent timeout. An
// unanswered picker is a cancellation and therefore a denial.
const defaultPickerTimeout = 2 * time.Minute

// GrantPicker is the host-rendered exact-resource picker. PickResource is
// called from a plugin host-service goroutine and blocks until the user picks
// or cancels. The plugin never supplies or widens the result.
type GrantPicker struct {
	mu      sync.Mutex
	queue   []*pickerRequest
	redraw  func()
	hosts   func() []GrantPickerHost
	timeout time.Duration
}

type pickerRequest struct {
	request    domainplugin.PickRequest
	host       string
	hostFilter string
	hostList   []GrantPickerHost
	path       string
	program    string
	digest     string
	policy     string
	args       string
	answer     chan pickerAnswer
}

type pickerAnswer struct {
	resource domainplugin.PickedResource
	cancel   bool
}

// GrantPickerOption customizes a GrantPicker.
type GrantPickerOption func(*GrantPicker)

// WithGrantPickerRedrawRequest sets the function called when a picker is
// queued or answered.
func WithGrantPickerRedrawRequest(fn func()) GrantPickerOption {
	return func(p *GrantPicker) { p.redraw = fn }
}

// WithGrantPickerTimeout overrides how long an unanswered picker waits.
func WithGrantPickerTimeout(timeout time.Duration) GrantPickerOption {
	return func(p *GrantPicker) {
		if timeout > 0 {
			p.timeout = timeout
		}
	}
}

// WithGrantPickerHosts supplies the saved Host catalog so Host pickers render
// a searchable list instead of a raw Host id field.
func WithGrantPickerHosts(fn func() []GrantPickerHost) GrantPickerOption {
	return func(p *GrantPicker) { p.hosts = fn }
}

// NewGrantPicker returns an empty picker queue.
func NewGrantPicker(opts ...GrantPickerOption) *GrantPicker {
	picker := &GrantPicker{timeout: defaultPickerTimeout}
	for _, opt := range opts {
		opt(picker)
	}
	return picker
}

var _ domainplugin.ResourcePicker = (*GrantPicker)(nil)

// PickResource queues one picker request and waits for the user's choice.
func (p *GrantPicker) PickResource(ctx context.Context,
	request domainplugin.PickRequest) (domainplugin.PickedResource, error) {
	if err := ctx.Err(); err != nil {
		return domainplugin.PickedResource{}, err
	}
	var hostList []GrantPickerHost
	if p.hosts != nil && (request.Kind == domainplugin.ScopeHost ||
		request.Kind == domainplugin.ScopeRemoteFiles ||
		request.Kind == domainplugin.ScopeProcess) {
		hostList = p.hosts()
	}
	queued := &pickerRequest{
		request:  request,
		host:     request.Host,
		hostList: hostList,
		answer:   make(chan pickerAnswer, 1),
	}
	p.mu.Lock()
	p.queue = append(p.queue, queued)
	p.mu.Unlock()
	p.requestRedraw()

	timer := time.NewTimer(p.timeout)
	defer timer.Stop()
	select {
	case answer := <-queued.answer:
		if answer.cancel {
			return domainplugin.PickedResource{}, context.Canceled
		}
		return answer.resource, nil
	case <-ctx.Done():
		p.remove(queued)
		return domainplugin.PickedResource{}, ctx.Err()
	case <-timer.C:
		p.remove(queued)
		return domainplugin.PickedResource{}, context.Canceled
	}
}

// Current returns the oldest pending picker request.
func (p *GrantPicker) Current() (domainplugin.PickRequest, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return domainplugin.PickRequest{}, false
	}
	return p.queue[0].request, true
}

// Pending reports how many picker requests are waiting.
func (p *GrantPicker) Pending() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue)
}

// HostInput returns the draft Host for the current picker request.
func (p *GrantPicker) HostInput() *string {
	return p.input(func(q *pickerRequest) *string { return &q.host })
}

// hostFilterInput returns the search query for the current Host list.
func (p *GrantPicker) hostFilterInput() *string {
	return p.input(func(q *pickerRequest) *string { return &q.hostFilter })
}

// hostOptions returns the snapshot of selectable Hosts for the current request.
func (p *GrantPicker) hostOptions() []GrantPickerHost {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return nil
	}
	return p.queue[0].hostList
}

// PathInput returns the draft path for the current picker request.
func (p *GrantPicker) PathInput() *string {
	return p.input(func(q *pickerRequest) *string { return &q.path })
}

// ProgramInput returns the draft program for the current picker request.
func (p *GrantPicker) ProgramInput() *string {
	return p.input(func(q *pickerRequest) *string { return &q.program })
}

// DigestInput returns the draft artifact digest for the current picker request.
func (p *GrantPicker) DigestInput() *string {
	return p.input(func(q *pickerRequest) *string { return &q.digest })
}

// ArgPolicyInput returns the draft argument policy for the current picker.
func (p *GrantPicker) ArgPolicyInput() *string {
	return p.input(func(q *pickerRequest) *string { return &q.policy })
}

// ArgumentsInput returns the draft process arguments for the current picker.
func (p *GrantPicker) ArgumentsInput() *string {
	return p.input(func(q *pickerRequest) *string { return &q.args })
}

func (p *GrantPicker) input(field func(*pickerRequest) *string) *string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return nil
	}
	return field(p.queue[0])
}

// Submit resolves the current picker request with the draft fields.
func (p *GrantPicker) Submit() bool {
	p.mu.Lock()
	if len(p.queue) == 0 {
		p.mu.Unlock()
		return false
	}
	queued := p.queue[0]
	p.queue = p.queue[1:]
	resource := domainplugin.PickedResource{
		Host:      strings.TrimSpace(queued.host),
		Path:      strings.TrimSpace(queued.path),
		Program:   strings.TrimSpace(queued.program),
		Digest:    strings.TrimSpace(queued.digest),
		ArgPolicy: strings.TrimSpace(queued.policy),
	}
	for _, argument := range strings.Fields(queued.args) {
		resource.Arguments = append(resource.Arguments, argument)
	}
	p.mu.Unlock()
	queued.answer <- pickerAnswer{resource: resource}
	p.requestRedraw()
	return true
}

// Cancel resolves the current picker request as cancelled.
func (p *GrantPicker) Cancel() bool {
	p.mu.Lock()
	if len(p.queue) == 0 {
		p.mu.Unlock()
		return false
	}
	queued := p.queue[0]
	p.queue = p.queue[1:]
	p.mu.Unlock()
	queued.answer <- pickerAnswer{cancel: true}
	p.requestRedraw()
	return true
}

func (p *GrantPicker) remove(request *pickerRequest) {
	p.mu.Lock()
	for index, queued := range p.queue {
		if queued == request {
			p.queue = append(p.queue[:index], p.queue[index+1:]...)
			break
		}
	}
	p.mu.Unlock()
	p.requestRedraw()
}

func (p *GrantPicker) requestRedraw() {
	if p.redraw != nil {
		p.redraw()
	}
}

// GrantPickerView renders the queued picker request as a modal. The guest
// cannot fill these fields; only the host user can submit them.
func GrantPickerView(p *GrantPicker) func(*ui.Context) {
	return func(c *ui.Context) {
		request, ok := p.Current()
		if !ok {
			return
		}
		m := locales.In(c.Locale())
		t := c.Theme()
		name := request.PluginName
		if name == "" {
			name = request.PluginID
		}
		open := true
		ui.Modal(c, &open, func() {
			ui.Column(c).Width(560).Padding(20).Gap(10).Background(t.Surface).Children(func() {
				ui.Text(c, m.GrantPickTitle(name)).FontSize(18).Bold()
				ui.Text(c, m.GrantConsentPermission(string(request.Permission))).
					FontSize(12).TextColor(t.TextMuted)
				if input := p.HostInput(); input != nil &&
					(request.Kind == domainplugin.ScopeHost ||
						request.Kind == domainplugin.ScopeRemoteFiles ||
						request.Kind == domainplugin.ScopeProcess) {
					ui.Text(c, m.GrantPickHost()).FontSize(12)
					options := p.hostOptions()
					if len(options) > 0 {
						filter := p.hostFilterInput()
						if filter != nil {
							ui.TextInput(c, filter).FillWidth()
						}
						needle := ""
						if filter != nil {
							needle = strings.ToLower(strings.TrimSpace(*filter))
						}
						ui.Scroll(c).FillWidth().Height(220).Children(func() {
							ui.Column(c).FillWidth().Gap(2).Children(func() {
								matched := 0
								for _, host := range options {
									if needle != "" &&
										!strings.Contains(strings.ToLower(host.Label), needle) &&
										!strings.Contains(strings.ToLower(host.Detail), needle) &&
										!strings.Contains(strings.ToLower(host.Group), needle) &&
										!strings.Contains(strings.ToLower(host.Protocol), needle) {
										continue
									}
									matched++
									selected := *input == host.ID
									hostID := host.ID
									row := ui.Row(c).FillWidth().Padding(6, 8).Gap(8).AlignItems(ui.Center)
									colors := kit.PopoverRow(c, row, selected)
									row.Children(func() {
										title := host.Label
										if title == "" {
											title = host.Detail
										}
										if title == "" {
											title = host.ID
										}
										label := ui.Text(c, title).FontSize(13).SingleLine().
											MinWidth(0).Grow(1).TextColor(colors.Text)
										if selected {
											label.Bold()
										}
										if host.Detail != "" && host.Detail != title {
											ui.Text(c, host.Detail).FontSize(11).SingleLine().
												MaxWidth(200).TextColor(colors.Muted)
										}
										if host.Protocol != "" {
											ui.Text(c, strings.ToUpper(host.Protocol)).FontSize(10).
												SingleLine().TextColor(colors.Muted)
										}
									})
									row.OnClick(func() {
										*input = hostID
										c.Invalidate()
									})
								}
								if matched == 0 {
									ui.Text(c, "No matching hosts").FontSize(12).TextColor(t.TextMuted).Padding(8, 4)
								}
							})
						})
					} else {
						ui.TextInput(c, input).Width(420)
					}
				}
				if input := p.PathInput(); input != nil &&
					(request.Kind == domainplugin.ScopeFiles ||
						request.Kind == domainplugin.ScopeRemoteFiles) {
					ui.Text(c, m.GrantPickPath()).FontSize(12)
					ui.TextInput(c, input).Width(420)
				}
				if request.Kind == domainplugin.ScopeProcess {
					if input := p.ProgramInput(); input != nil {
						ui.Text(c, m.GrantPickProgram()).FontSize(12)
						ui.TextInput(c, input).Width(420)
					}
					if input := p.DigestInput(); input != nil {
						ui.Text(c, m.GrantPickDigest()).FontSize(12)
						ui.TextInput(c, input).Width(420)
					}
					if input := p.ArgPolicyInput(); input != nil {
						ui.Text(c, m.GrantPickArgPolicy()).FontSize(12)
						ui.TextInput(c, input).Width(420)
					}
					if input := p.ArgumentsInput(); input != nil {
						ui.Text(c, m.GrantPickArguments()).FontSize(12)
						ui.TextInput(c, input).Width(420)
					}
				}
				ui.Row(c).Gap(8).Children(func() {
					if ui.PrimaryButton(c, m.GrantPickConfirm()).Clicked() {
						p.Submit()
						c.Invalidate()
					}
					if ui.Button(c, m.GrantPickCancel()).Clicked() {
						p.Cancel()
						c.Invalidate()
					}
				})
			})
		})
	}
}
