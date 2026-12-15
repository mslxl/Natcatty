//go:build !ios && !android && !js

package noteswebviewsmoke

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

const (
	smokeScheme = "natcatty-note-smoke"
	smokeURL    = smokeScheme + "://fixture/ui/index.html"
)

type smokeReport struct {
	Schema    int      `json:"schema"`
	Platform  string   `json:"platform"`
	Engine    string   `json:"engine"`
	UserAgent string   `json:"userAgent"`
	Checks    []string `json:"checks"`
}

type fixtureServer struct {
	mu    sync.Mutex
	saved string
}

func (s *fixtureServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/__smoke_save" {
		s.serveSave(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	switch r.URL.Path {
	case "/ui/index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy",
			appplugin.WebviewCSPFor(domainplugin.WebviewCSPProfileRichMarkdown))
		_, _ = io.WriteString(w, smokeHTML)
	case "/fixture.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = io.WriteString(w, smokeJS)
	default:
		http.NotFound(w, r)
	}
}

func (s *fixtureServer) serveSave(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		saved := s.saved
		s.mu.Unlock()
		if saved == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, saved)
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
		if err != nil {
			http.Error(w, "read failed", http.StatusBadRequest)
			return
		}
		if len(body) > 1<<20 {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		s.mu.Lock()
		s.saved = string(body)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("NATCATTY_WEBVIEW_SMOKE") != "1" {
		fmt.Fprintln(os.Stderr,
			"skipping native WebView smoke; set NATCATTY_WEBVIEW_SMOKE=1 in a desktop session")
		os.Exit(0)
	}
	if err := mygo.Protocol.Handle(smokeScheme, &fixtureServer{}); err != nil {
		fmt.Fprintf(os.Stderr, "register WebView smoke scheme: %v\n", err)
		os.Exit(1)
	}
	mygo.App.OnWindowAllClosed(func() {})
	code := 1
	mygo.App.WhenReady(func() {
		go func() {
			code = m.Run()
			mygo.App.Quit()
		}()
	})
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "run WebView smoke: %v\n", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func TestNativeWebviewSmoke(t *testing.T) {
	engine, err := expectedEngine(runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	session := mygo.NewEphemeralSession()
	win, webview := openSmokeWebView(t, session)
	waitUntil(t, webview.Page(), "window.__smoke && window.__smoke.ready === true")

	userAgent, err := mygo.EvalAs[string](webview.Page(), "navigator.userAgent")
	if err != nil {
		t.Fatalf("read WebView user agent: %v", err)
	}
	if err := verifyEngine(engine, userAgent); err != nil {
		t.Fatalf("native WebView is not the expected engine: %v", err)
	}

	passed, err := mygo.EvalAs[bool](webview.Page(),
		`window.__smoke.run().then(result => result.every(Boolean))`)
	if err != nil {
		t.Fatalf("run browser checks: %v", err)
	}
	if !passed {
		failures, _ := mygo.EvalAs[string](webview.Page(),
			`JSON.stringify(window.__smoke.lastResult)`)
		t.Fatalf("browser checks failed: %s", failures)
	}
	saved := 128 << 10
	restored, err := mygo.EvalAs[string](webview.Page(),
		`fetch("/__smoke_save").then(response => response.text()).then(text => String(text.length))`)
	if err != nil || restored != fmt.Sprint(saved+len("save-reopen:")) {
		t.Fatalf("page did not retain the saved document: length=%q err=%v", restored, err)
	}

	win.Close()
	reopened, reopenedView := openSmokeWebView(t, session)
	defer reopened.Close()
	waitUntil(t, reopenedView.Page(), "window.__smoke && window.__smoke.ready === true")
	reopenedOK, err := mygo.EvalAs[bool](reopenedView.Page(),
		`window.__smoke.restored.startsWith("save-reopen:") &&
		 window.__smoke.restored.length === 131084`)
	if err != nil || !reopenedOK {
		t.Fatalf("reopened page did not recover the saved document: ok=%v err=%v", reopenedOK, err)
	}

	report := smokeReport{
		Schema:    1,
		Platform:  runtime.GOOS,
		Engine:    engine,
		UserAgent: userAgent,
		Checks: []string{
			"csp-script-self",
			"csp-inline-blocked",
			"csp-remote-image-blocked",
			"csp-connect-self",
			"ime-composition",
			"clipboard-image-paste-event",
			"blob-image",
			"save-reopen",
		},
	}
	if path := os.Getenv("NATCATTY_WEBVIEW_SMOKE_RESULT"); path != "" {
		if err := writeReport(path, report); err != nil {
			t.Fatalf("write smoke report: %v", err)
		}
	}
}

func openSmokeWebView(t *testing.T, session *mygo.Session) (*mygo.Window, *mygo.WebView) {
	t.Helper()
	var webview *mygo.WebView
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:  "Notes WebView smoke",
		Hidden: true,
		Width:  640,
		Height: 480,
		Content: ui.View(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				if webview != nil {
					ui.WebView(c, webview).Fill()
				}
			})
		}),
	})
	var err error
	webview, err = win.NewWebView(mygo.WebViewOptions{
		URL: smokeURL,
		Page: mygo.PageOptions{
			DevTools:  mygo.DevToolsDisabled,
			Untrusted: true,
			Session:   session,
		},
	})
	if err != nil {
		win.Close()
		t.Fatalf("create native WebView: %v", err)
	}
	win.Invalidate()
	return win, webview
}

func waitUntil(t *testing.T, page *mygo.Page, expression string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("timed out waiting for %s", expression)
		}
		ctx, cancel := context.WithTimeout(context.Background(), min(remaining, 2*time.Second))
		ready, err := page.EvalContext(ctx, expression)
		cancel()
		if err == nil {
			if ok, _ := ready.(bool); ok {
				return
			}
		}
		timer := time.NewTimer(100 * time.Millisecond)
		<-timer.C
	}
}

func expectedEngine(goos string) (string, error) {
	switch goos {
	case "darwin":
		return "wkwebview", nil
	case "windows":
		return "webview2", nil
	case "linux":
		return "webkitgtk", nil
	default:
		return "", fmt.Errorf("unsupported native WebView platform %q", goos)
	}
}

func verifyEngine(engine, userAgent string) error {
	switch engine {
	case "wkwebview":
		if !strings.Contains(userAgent, "Macintosh") ||
			!strings.Contains(userAgent, "AppleWebKit") ||
			strings.Contains(userAgent, "Chrome/") ||
			strings.Contains(userAgent, "Edg/") {
			return fmt.Errorf("WKWebView user agent %q", userAgent)
		}
	case "webview2":
		if !strings.Contains(userAgent, "Windows") ||
			(!strings.Contains(userAgent, "Edg/") && !strings.Contains(userAgent, "Edge/")) {
			return fmt.Errorf("WebView2 user agent %q", userAgent)
		}
	case "webkitgtk":
		if !strings.Contains(userAgent, "Linux") ||
			!strings.Contains(userAgent, "AppleWebKit") ||
			strings.Contains(userAgent, "Chrome/") {
			return fmt.Errorf("WebKitGTK user agent %q", userAgent)
		}
	default:
		return errors.New("unknown native WebView engine")
	}
	return nil
}

func writeReport(path string, report smokeReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

const smokeHTML = `<!doctype html>
<html>
<head>
  <meta charset="utf-8">
  <title>Notes WebView smoke</title>
  <script>window.__inlineRan = true</script>
  <script src="/fixture.js"></script>
</head>
<body><textarea id="editor" aria-label="editor"></textarea></body>
</html>`

const smokeJS = `(() => {
  const state = {
    ready: false,
    restored: "",
    lastResult: null,
    loaded: fetch("/__smoke_save").then(async response =>
      response.status === 204 ? "" : await response.text()
    ).then(text => {
      state.restored = text;
      state.ready = true;
    })
  };
  window.__smoke = state;

  const waitForViolation = directive => new Promise(resolve => {
    const timer = setTimeout(() => resolve(false), 5000);
    document.addEventListener("securitypolicyviolation", event => {
      const actual = event.effectiveDirective || event.violatedDirective || "";
      if (!actual.startsWith(directive)) return;
      clearTimeout(timer);
      resolve(true);
    }, {once: true});
  });

  state.run = async () => {
    await state.loaded;
    const canvas = document.createElement("canvas");
    canvas.width = 1;
    canvas.height = 1;
    canvas.getContext("2d").fillRect(0, 0, 1, 1);
    const imageBlob = await new Promise(resolve =>
      canvas.toBlob(resolve, "image/png")
    );
    const editor = document.getElementById("editor");
    let composed = "";
    editor.addEventListener("compositionstart", () => { composed = "start"; });
    editor.addEventListener("compositionend", event => { composed += ":" + event.data; });
    editor.dispatchEvent(new CompositionEvent("compositionstart", {bubbles: true}));
    editor.value = "你";
    editor.dispatchEvent(new InputEvent("input", {
      bubbles: true,
      data: "你",
      inputType: "insertCompositionText",
      isComposing: true
    }));
    editor.dispatchEvent(new CompositionEvent("compositionend", {
      bubbles: true,
      data: "你"
    }));
    const keyComposing = new KeyboardEvent("keydown", {
      key: "Process",
      isComposing: true
    }).isComposing;

    const transfer = new DataTransfer();
    transfer.items.add(new File([imageBlob], "dot.png", {type: "image/png"}));
    let pastedType = "";
    editor.addEventListener("paste", event => {
      pastedType = event.clipboardData.files[0]?.type || "";
      event.preventDefault();
    }, {once: true});
    editor.dispatchEvent(new ClipboardEvent("paste", {
      bubbles: true,
      cancelable: true,
      clipboardData: transfer
    }));

    const blobURL = URL.createObjectURL(imageBlob);
    const image = new Image();
    const blobLoads = new Promise(resolve => {
      image.addEventListener("load", () => resolve(true), {once: true});
      image.addEventListener("error", () => resolve(false), {once: true});
      image.src = blobURL;
    });
    const blobImage = await blobLoads && image.naturalWidth === 1 && image.naturalHeight === 1;
    URL.revokeObjectURL(blobURL);

    const remoteBlocked = waitForViolation("img-src");
    const remote = new Image();
    remote.src = "https://example.invalid/natcatty-note-smoke.png";

    const saved = "save-reopen:" + "x".repeat(128 * 1024);
    const saveResponse = await fetch("/__smoke_save", {method: "POST", body: saved});
    const readResponse = await fetch("/__smoke_save");
    const saveReopen = saveResponse.status === 204 &&
      readResponse.ok && await readResponse.text() === saved;

    state.lastResult = {
      "csp-script-self": window.__inlineRan !== true,
      "csp-inline-blocked": window.__inlineRan !== true,
      "csp-remote-image-blocked": await remoteBlocked,
      "csp-connect-self": saveReopen,
      "ime-composition": composed === "start:你" && editor.value === "你" && keyComposing,
      "clipboard-image-paste-event": pastedType === "image/png",
      "blob-image": blobImage,
      "save-reopen": saveReopen
    };
    return Object.values(state.lastResult);
  };
})()`
