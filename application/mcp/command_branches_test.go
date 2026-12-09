package mcp

import (
	"errors"
	"strings"
	"testing"
)

// requireBlockedTyped proves a blocked command names the expected rule and that
// the rule reaches the protocol as a *Error with CodeCommandBlocked. The typed
// envelope is what clients branch on; the English message is not.
func requireBlockedTyped(t *testing.T, command string, shell ShellKind, wantRule string) {
	t.Helper()
	rule, matched := CheckCommandBlocklist(command, shell)
	if !matched {
		t.Fatalf("CheckCommandBlocklist(%q, %q) allowed; want rule %s", command, shell, wantRule)
	}
	if rule.Name != wantRule {
		t.Fatalf("CheckCommandBlocklist(%q, %q) rule = %q; want %q", command, shell, rule.Name, wantRule)
	}
	err := CommandBlockedError("terminal_execute", rule)
	var typed *Error
	if !errors.As(err, &typed) {
		t.Fatalf("CommandBlockedError returned %T; want *Error", err)
	}
	if typed.Code != CodeCommandBlocked || typed.Rule != wantRule {
		t.Fatalf("typed error = %#v; want code %s rule %s", typed, CodeCommandBlocked, wantRule)
	}
	if !strings.Contains(typed.Error(), wantRule) || !strings.Contains(typed.Error(), "terminal_execute") {
		t.Fatalf("typed error text = %q; want rule and tool", typed.Error())
	}
}

// TestCanonicalizeANSICWordEscapes covers the ANSI-C escape forms that can
// build a command word. Most were previously untested; the hex, unicode, and
// octal paths are the ones an obfuscated command uses.
func TestCanonicalizeANSICWordEscapes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"octal", `$'\162\155' -rf /tmp/x`, `rm -rf /tmp/x`},
		{"unicode four digit", `$'\u0072\u006d' -rf /tmp/x`, `rm -rf /tmp/x`},
		{"unicode eight digit", `$'\U00000072\U0000006d' -rf /tmp/x`, `rm -rf /tmp/x`},
		{"uppercase hex digits", `$'\x52\x4D' -rf /tmp/x`, `RM -rf /tmp/x`},
		{"unknown hex escape falls back", `$'\xZZ'`, `xZZ`},
		{"control escapes", `$'a\nb\tc\r\a\b\e\f\v'`, "a\nb\tc\r\a\b\x1b\f\v"},
		{"escaped backslash and question", `$'\\\?'`, "?"},
		{"unterminated ANSI-C word", `$'abc`, `abc`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := CanonicalizeCommand(testCase.in, ShellKindPOSIX)
			if got != testCase.want {
				t.Fatalf("CanonicalizeCommand(%q) = %q; want %q", testCase.in, got, testCase.want)
			}
		})
	}
}

// TestCommandBlocklistANSICEncodedCommandsAreBlocked proves the escape forms
// that decode to a hazardous command word are still rejected with the specific
// rule, not just the fail-closed "unresolvable" fallback.
func TestCommandBlocklistANSICEncodedCommandsAreBlocked(t *testing.T) {
	for _, command := range []string{
		`$'\162\155' -rf /tmp/x`,
		`$'\u0072\u006d' -rf /tmp/x`,
		`$'\U00000072\U0000006d' -rf /tmp/x`,
		`$'\x52\x4D' -rf /tmp/x`,
	} {
		requireBlockedTyped(t, command, ShellKindPOSIX, "common.rm-recursive-force")
	}
}

// TestCommandBlocklistPipeWrapperAndRedirectionBranches covers the wrapper,
// option-value, assignment, and redirection paths in pipeCommandIsShell. These
// are the branches that decide whether the command after a pipe is a shell,
// including when a bare redirection consumes its target word.
func TestCommandBlocklistPipeWrapperAndRedirectionBranches(t *testing.T) {
	blocked := []string{
		`printf x | > /tmp/out sh`,
		`printf x | 2>/tmp/out sh`,
		`printf x | 2>&1 bash`,
		// bash accepts the fd-duplication target separated by whitespace, so a
		// word ending at the operator still needs its next word consumed.
		`printf x | 2>& 1 bash`,
		`printf x | 0<& 0 bash`,
		`printf x | >& /tmp/out bash`,
		`printf x | 2>& /tmp/out bash`,
		`printf x | 1>& 2 zsh`,
		`printf x | 2>&- bash`,
		// bash varredir: `{name}` is a file-descriptor prefix, attached or
		// separated, and must not hide the shell command behind its target.
		`printf x | {fd}>&1 bash`,
		`printf x | {fd}>& 1 bash`,
		`printf x | {fd}>/tmp/out bash`,
		`printf x | {fd}> /tmp/out bash`,
		// A grouping run before the varredir must not hide it either.
		`printf x | ({fd}>&1 bash)`,
		`printf x | ({fd}>& 1 bash)`,
		`printf x | ({fd}>/tmp/out bash)`,
		`printf x | ({fd}> /tmp/out bash)`,
		`printf x | FOO=1 sh`,
		`printf x | timeout -s KILL 5 sh`,
		`printf x | chroot /tmp sh`,
		`printf x | ssh host bash`,
		`printf x | /usr/bin/timeout 5 bash`,
	}
	for _, command := range blocked {
		requireBlockedTyped(t, command, ShellKindPOSIX, "posixNative.pipe-to-shell")
	}

	allowed := []string{
		`printf x | > /tmp/out head`,
		`printf x | 2>/tmp/out head`,
		`printf x | 2>&1 head`,
		`printf x | 2>& 1 head`,
		`printf x | 0<& 0 head`,
		`printf x | >& /tmp/out head`,
		`printf x | 2>& /tmp/out head`,
		`printf x | 2>&- head`,
		`printf x | {fd}>&1 head`,
		`printf x | {fd}>& 1 head`,
		`printf x | {fd}>/tmp/out head`,
		`printf x | {fd}> /tmp/out head`,
		`printf x | ({fd}>&1 head)`,
		`printf x | ({fd}>& 1 head)`,
		`printf x | ({fd}>/tmp/out head)`,
		`printf x | ({fd}> /tmp/out head)`,
		// Brace expansion is not a varredir and must stay allowed.
		`printf x | {a,b}>/tmp/out head`,
		`printf x | FOO=1 head`,
		`printf x | timeout 5 head`,
		`printf x | ssh host head`,
	}
	for _, command := range allowed {
		if rule, matched := CheckCommandBlocklist(command, ShellKindPOSIX); matched {
			t.Fatalf("CheckCommandBlocklist(%q) blocked by %s; want allowed", command, rule.Name)
		}
	}
}

// TestCommandBlocklistPowerShellStatementBranches covers the narrow read and
// assignment allowance on the fail-closed path: a one-value assignment stays
// allowed, while an assignment whose value has more than one word is still
// judged as a command.
func TestCommandBlocklistPowerShellStatementBranches(t *testing.T) {
	requireBlockedTyped(t, `$D = Remove-Item -Recurse -Force C:\temp`,
		ShellKindPowerShell, "powershell.remove-recursive-force")
	requireBlockedTyped(t, `$D = $CMD extra`, ShellKindPowerShell, "common.unresolvable-command")

	allowed := []string{
		`$D=Remove-Item`,
		`$D = $env:PATH`,
		`${env:PATH}`,
	}
	for _, command := range allowed {
		if rule, matched := CheckCommandBlocklist(command, ShellKindPowerShell); matched {
			t.Fatalf("CheckCommandBlocklist(%q) blocked by %s; want allowed", command, rule.Name)
		}
	}
}

// TestCanonicalizePowerShellQuoteEscapes covers the backtick-newline and
// doubled-quote escape branches that canonicalizePowerShellQuotes adds on top
// of the simpler cases in TestCanonicalizeHelpers.
func TestCanonicalizePowerShellQuoteEscapes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"backtick crlf continuation", "Remove-Item -Rec`\r\nurse -Force", "Remove-Item -Recurse -Force"},
		{"backtick at end of line", "abc`", "abc"},
		{"doubled single quote", `'it''s'`, `it's`},
		{"doubled double quote", `"a""b"`, `a"b`},
		{"backtick escaped double quote inside double quotes", "\"a`\"b\"", `a"b`},
		{"unterminated single quote", `'abc`, "abc"},
		{"unterminated double quote", `"abc`, "abc"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := CanonicalizeCommand(testCase.in, ShellKindPowerShell)
			if got != testCase.want {
				t.Fatalf("CanonicalizeCommand(%q) = %q; want %q", testCase.in, got, testCase.want)
			}
		})
	}
}
