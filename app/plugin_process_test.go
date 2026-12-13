package app

import (
	"strings"
	"testing"

	appplugin "github.com/mslxl/natcatty/application/plugin"
)

func TestRemoteProcessCommandComposesWorkingDirectoryBeforeExec(t *testing.T) {
	command := remoteProcessCommand(appplugin.RemoteProcessSpec{
		Path:             "/tmp/artifact",
		Arguments:        []string{"--flag", "two words", "it's quoted"},
		Environment:      map[string]string{"LANG": "C.UTF-8", "PATH": "/usr/bin"},
		WorkingDirectory: "/srv/app dir",
	})
	want := `cd '/srv/app dir' && exec env -i LANG='C.UTF-8' PATH='/usr/bin' ` +
		`'/tmp/artifact' '--flag' 'two words' 'it'\''s quoted'`
	if command != want {
		t.Fatalf("remote command = %q, want %q", command, want)
	}
	if strings.HasPrefix(command, "env -i") {
		t.Fatal("working directory must be changed before exec, not passed to env")
	}
}

func TestRemoteProcessCommandQuotesEveryGuestValue(t *testing.T) {
	command := remoteProcessCommand(appplugin.RemoteProcessSpec{
		Path:        "/tmp/artifact",
		Arguments:   []string{"; rm -rf /", "$(id)", "`id`", "a b"},
		Environment: map[string]string{"LANG": "x'; touch /tmp/pwned; '", "BAD KEY": "ignored"},
	})
	want := `exec env -i LANG='x'\''; touch /tmp/pwned; '\''' '/tmp/artifact' ` +
		`'; rm -rf /' '$(id)' '` + "`id`" + `' 'a b'`
	if command != want {
		t.Fatalf("remote command = %q, want %q", command, want)
	}
	if strings.Contains(command, "BAD KEY") {
		t.Fatalf("invalid environment key reached the command: %q", command)
	}
}
