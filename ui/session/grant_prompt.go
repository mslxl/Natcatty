package sessionui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
)

// defaultGrantTimeout matches the plugin service consent timeout. An
// unanswered consent prompt is a denial.
const defaultGrantTimeout = 2 * time.Minute

// GrantPrompt is the host-rendered consent surface for plugin resource grants.
// ConfirmConsent is called from a plugin host-service goroutine and blocks
// until the user answers. The UI reads Current on the UI thread and calls
// Answer. A timeout is reported as context.DeadlineExceeded so the service can
// audit it as a timeout rather than a click.
type GrantPrompt struct {
	mu      sync.Mutex
	queue   []*grantRequest
	redraw  func()
	timeout time.Duration
}

type grantRequest struct {
	request domainplugin.ConsentRequest
	answer  chan domainplugin.ConsentDecision
}

// GrantPromptOption customizes a GrantPrompt.
type GrantPromptOption func(*GrantPrompt)

// WithGrantPromptRedrawRequest sets the function called when a prompt is
// queued or answered.
func WithGrantPromptRedrawRequest(fn func()) GrantPromptOption {
	return func(p *GrantPrompt) { p.redraw = fn }
}

// WithGrantPromptTimeout overrides how long an unanswered prompt waits.
func WithGrantPromptTimeout(timeout time.Duration) GrantPromptOption {
	return func(p *GrantPrompt) {
		if timeout > 0 {
			p.timeout = timeout
		}
	}
}

// NewGrantPrompt returns an empty consent prompt queue.
func NewGrantPrompt(opts ...GrantPromptOption) *GrantPrompt {
	prompt := &GrantPrompt{timeout: defaultGrantTimeout}
	for _, opt := range opts {
		opt(prompt)
	}
	return prompt
}

var _ domainplugin.ConsentPrompter = (*GrantPrompt)(nil)

// ConfirmConsent queues one grant request and waits for the user's answer.
func (p *GrantPrompt) ConfirmConsent(ctx context.Context,
	request domainplugin.ConsentRequest) (domainplugin.ConsentDecision, error) {
	if err := ctx.Err(); err != nil {
		return domainplugin.ConsentDecision{}, err
	}
	queued := &grantRequest{request: request, answer: make(chan domainplugin.ConsentDecision, 1)}
	p.mu.Lock()
	p.queue = append(p.queue, queued)
	p.mu.Unlock()
	p.requestRedraw()

	timer := time.NewTimer(p.timeout)
	defer timer.Stop()
	select {
	case decision := <-queued.answer:
		return decision, nil
	case <-ctx.Done():
		p.remove(queued)
		return domainplugin.ConsentDecision{}, ctx.Err()
	case <-timer.C:
		p.remove(queued)
		return domainplugin.ConsentDecision{}, fmt.Errorf(
			"%w: the grant consent prompt expired", context.DeadlineExceeded)
	}
}

// Current returns the oldest pending consent request.
func (p *GrantPrompt) Current() (domainplugin.ConsentRequest, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return domainplugin.ConsentRequest{}, false
	}
	return p.queue[0].request, true
}

// Pending reports how many consent requests are waiting.
func (p *GrantPrompt) Pending() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue)
}

// Answer resolves the oldest consent request and reports whether one waited.
func (p *GrantPrompt) Answer(decision domainplugin.ConsentDecision) bool {
	p.mu.Lock()
	if len(p.queue) == 0 {
		p.mu.Unlock()
		return false
	}
	request := p.queue[0]
	p.queue = p.queue[1:]
	p.mu.Unlock()
	request.answer <- decision
	p.requestRedraw()
	return true
}

func (p *GrantPrompt) remove(request *grantRequest) {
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

func (p *GrantPrompt) requestRedraw() {
	if p.redraw != nil {
		p.redraw()
	}
}

// GrantConsentView renders the queued consent request as a modal. It names the
// plugin, the exact resource descriptor, the persistence choices, and the risk
// code, and offers allow once, allow always, and deny.
func GrantConsentView(p *GrantPrompt) func(*ui.Context) {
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
				ui.Text(c, m.GrantConsentTitle(name)).FontSize(18).Bold().
					TextColor(uitheme.DangerText(t))
				ui.Text(c, m.GrantConsentBody()).TextColor(t.TextMuted)
				ui.Text(c, m.GrantConsentPermission(string(request.Permission))).FontSize(12)
				ui.Text(c, m.GrantConsentResource(grantScopeDescription(request.Scope))).
					FontSize(12).MinWidth(0)
				for _, detail := range request.Details {
					ui.Text(c, detail.Name+": "+detail.Value).FontSize(12).MinWidth(0)
				}
				ui.Text(c, m.GrantConsentRisk(string(request.Risk))).FontSize(12).
					TextColor(uitheme.DangerText(t))
				persistence := m.GrantConsentPersistenceSession() + " / " +
					m.GrantConsentPersistencePersistent()
				ui.Text(c, m.GrantConsentPersistence(persistence)).FontSize(12).
					TextColor(t.TextMuted)

				ui.Row(c).Gap(8).Children(func() {
					if ui.PrimaryButton(c, m.GrantConsentAllowOnce()).Clicked() {
						p.Answer(domainplugin.ConsentDecision{Allow: true})
						c.Invalidate()
					}
					if ui.Button(c, m.GrantConsentAllowAlways()).Clicked() {
						p.Answer(domainplugin.ConsentDecision{Allow: true, Persist: true})
						c.Invalidate()
					}
					if ui.Button(c, m.GrantConsentDeny()).Clicked() {
						p.Answer(domainplugin.ConsentDecision{})
						c.Invalidate()
					}
				})
			})
		})
	}
}

// grantScopeDescription is the host-rendered exact resource. Process arguments
// are shown to the user because they are part of the exact resource; they are
// never written to the audit log.
func grantScopeDescription(scope domainplugin.Scope) string {
	if scope.IsZero() {
		return "none"
	}
	parts := []string{string(scope.Kind)}
	add := func(name, value string) {
		if value != "" {
			parts = append(parts, name+"="+value)
		}
	}
	add("host", scope.Host)
	add("path", scope.Path)
	if len(scope.Ports) > 0 {
		ports := make([]string, 0, len(scope.Ports))
		for _, port := range scope.Ports {
			ports = append(ports, strconv.Itoa(port))
		}
		add("ports", strings.Join(ports, ","))
	}
	add("protocol", scope.Protocol)
	add("tls", scope.TLS)
	add("via", scope.ViaHost)
	if len(scope.ALPN) > 0 {
		add("alpn", strings.Join(scope.ALPN, ","))
	}
	add("access", scope.Access)
	if scope.Exact {
		add("exact", "true")
	}
	add("program", scope.Program)
	add("digest", scope.Digest)
	add("arg_policy", scope.ArgPolicy)
	if len(scope.Arguments) > 0 {
		add("arguments", strings.Join(scope.Arguments, " "))
	}
	add("session", scope.Session)
	add("field", scope.Field)
	add("event", scope.Event)
	add("key", scope.Key)
	add("provider", scope.Provider)
	add("service", scope.Service)
	add("version", scope.Version)
	return strings.Join(parts, " ")
}
