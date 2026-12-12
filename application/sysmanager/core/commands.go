package core

import (
	"fmt"
	"strconv"
	"strings"

	domainmonitor "github.com/mslxl/natcatty/domain/monitor"
)

// The command templates mirror the original Electron system-manager bridge.
// They are fixed strings: markers separate a probe's output, unrelated shell
// noise falls outside the sections, and a Host without a command prints the
// typed marker the parser turns into a degraded state.

const (
	markerUnavailable = "__NC_UNAVAILABLE"
	markerOS          = "__NC_OS"
	markerHasPrefix   = "__NC_HAS_"
)

// probeCommand reports the remote OS and which commands exist. The core list
// stays one line so ticket 45's surface keeps its probe contract; the extended
// tools follow so a missing tmux, Docker, or accelerator collector is a typed
// capability rather than a failed command.
func probeCommand() string {
	return `printf "` + markerOS + `=%s\n" "$(uname -s 2>/dev/null || echo Unknown)"; ` +
		`for c in ps top ss netstat lsof systemctl; do ` +
		`if command -v "$c" >/dev/null 2>&1; then printf "` + markerHasPrefix + `%s=1\n" "$c"; fi; done; ` +
		`for c in tmux docker podman nerdctl kubectl nvidia-smi npu-smi; do ` +
		`if command -v "$c" >/dev/null 2>&1; then printf "` + markerHasPrefix + `%s=1\n" "$c"; fi; done`
}

// processesCommand is the original's process list with a typed marker when
// neither ps nor top exists.
func processesCommand() string {
	return `if command -v ps >/dev/null 2>&1 || command -v top >/dev/null 2>&1; then ` +
		`ps -eo pid= -o ppid= -o user= -o stat= -o pcpu= -o pmem= -o rss= -o vsz= -o etime= -o args= 2>/dev/null ` +
		`|| top -b -n 1 2>/dev/null || ps ww 2>/dev/null || ps 2>/dev/null; ` +
		`else printf "` + markerUnavailable + `=processes\n"; fi`
}

// portsCommand runs every available collector, as the original did: macOS
// often lacks useful netstat PID columns and lsof fills the gap.
func portsCommand() string {
	return `printf "%s\n" "__NC_PORTS_BEGIN__"; ` +
		`if command -v ss >/dev/null 2>&1; then printf "%s\n" "__NC_SS__"; ` +
		`ss -H -tulnp 2>/dev/null || ss -tulnp 2>/dev/null || true; fi; ` +
		`if command -v netstat >/dev/null 2>&1; then printf "%s\n" "__NC_NETSTAT__"; ` +
		`if netstat -lntup 2>/dev/null; then :; ` +
		`elif netstat -lntp 2>/dev/null; then netstat -lnup 2>/dev/null || true; ` +
		`elif netstat -anv -p tcp >/dev/null 2>&1; then ` +
		`netstat -anv -p tcp 2>/dev/null | grep -i LISTEN || true; ` +
		`netstat -anv -p udp 2>/dev/null || true; ` +
		`else netstat -anp 2>/dev/null | grep -Ei 'LISTEN|^udp' || netstat -an 2>/dev/null | grep -Ei 'LISTEN|^udp' || true; fi; fi; ` +
		`if command -v lsof >/dev/null 2>&1; then printf "%s\n" "__NC_LSOF__"; ` +
		`lsof -nP -iTCP -sTCP:LISTEN 2>/dev/null || true; ` +
		`lsof -nP -iUDP -sUDP:Idle 2>/dev/null || true; fi; ` +
		`printf "%s\n" "__NC_PORTS_END__"`
}

// servicesCommand lists system and user units. --plain needs systemd ~230,
// so an older host falls back to the column-format output.
func servicesCommand() string {
	return `printf "%s\n" "__NC_SERVICES_BEGIN__"; ` +
		`if command -v systemctl >/dev/null 2>&1; then printf "%s\n" "__NC_SYSTEM__"; ` +
		`systemctl list-units --type=service --all --no-pager --no-legend --plain 2>/dev/null ` +
		`|| systemctl list-units --type=service --all --no-pager --no-legend 2>/dev/null || true; ` +
		`printf "%s\n" "__NC_USER__"; ` +
		`systemctl --user list-units --type=service --all --no-pager --no-legend --plain 2>/dev/null ` +
		`|| systemctl --user list-units --type=service --all --no-pager --no-legend 2>/dev/null || true; ` +
		`else printf "` + markerUnavailable + `=systemctl\n"; fi; ` +
		`printf "%s\n" "__NC_SERVICES_END__"`
}

func overviewCommand() string {
	return `export LC_ALL=C; ostype=$(uname -s 2>/dev/null || echo Unknown); ` +
		`if [ "$ostype" = "Darwin" ]; then ` + darwinOverview + `; ` + domainmonitor.DarwinOverviewDetails + `; ` +
		`elif [ "$ostype" = "Linux" ]; then ` + linuxOverview + `; ` + domainmonitor.LinuxOverviewDetails + `; ` +
		`else printf "MODE:unsupported|OS:%s\n" "$ostype"; exit 0; fi; ` +
		`ps -A -o pid= -o pmem= -o comm= 2>/dev/null | sort -k2,2nr | head -n 5 | sed 's/^/OVERVIEW_PROCESS:/'`
}

const linuxOverview = `host=$(hostname 2>/dev/null || uname -n 2>/dev/null); ` +
	`osname=$(awk -F= '/^PRETTY_NAME=/{gsub(/"/,"",$2);print $2;exit}' /etc/os-release 2>/dev/null); ` +
	`[ -n "$osname" ] || osname=$(uname -s 2>/dev/null); ` +
	`kernel=$(uname -r 2>/dev/null); ` +
	`uptime=$(awk '{printf "%.0f",$1}' /proc/uptime 2>/dev/null); ` +
	`load=$(awk '{print $1" "$2" "$3}' /proc/loadavg 2>/dev/null); ` +
	`cores=$(nproc 2>/dev/null || grep -c '^processor' /proc/cpuinfo 2>/dev/null); ` +
	`cpuraw=$(awk '/^cpu /{t=0;for(i=2;i<=NF&&i<=9;i++)t+=$i;printf "%.0f %.0f",t,$5}' /proc/stat 2>/dev/null); ` +
	`percore=$(awk '/^cpu[0-9]+ /{t=0;for(i=2;i<=NF&&i<=9;i++)t+=$i;printf "%s%.0f:%.0f",(n++?",":""),t,$5}' /proc/stat 2>/dev/null); ` +
	`mem=$(awk '/^MemTotal:/{t=$2}/^MemFree:/{f=$2}/^Buffers:/{b=$2}/^Cached:/{c=$2}/^SReclaimable:/{s=$2}END{if(t>0)printf "%d %d",(t-f-b-c-s)/1024,t/1024}' /proc/meminfo 2>/dev/null); ` +
	`swap=$(awk '/^SwapTotal:/{t=$2}/^SwapFree:/{f=$2}END{if(t>0)printf "%d %d",(t-f)/1024,t/1024}' /proc/meminfo 2>/dev/null); ` +
	`disk=$(df -Pk / 2>/dev/null | awk 'NR==2{printf "%.1f %.1f",$3/1048576,$2/1048576}'); ` +
	`printf "MODE:linux|HOST:%s|OS:%s|KERNEL:%s|UPTIME:%s|LOAD:%s|CORES:%s|CPURAW:%s|PERCORERAW:%s|MEM:%s|SWAP:%s|DISK:%s\n" ` +
	`"$host" "$osname" "$kernel" "$uptime" "$load" "$cores" "$cpuraw" "$percore" "$mem" "$swap" "$disk"`

const darwinOverview = `host=$(hostname 2>/dev/null || uname -n 2>/dev/null); ` +
	`osname=$(printf "%s %s" "$(sw_vers -productName 2>/dev/null)" "$(sw_vers -productVersion 2>/dev/null)" | sed 's/[[:space:]]*$//'); ` +
	`kernel=$(uname -r 2>/dev/null); ` +
	`bootsec=$(sysctl -n kern.boottime 2>/dev/null | awk -F'[ ,]+' '{for(i=1;i<=NF;i++){if($i=="sec"){print $(i+2);exit}}}'); ` +
	`nowsec=$(date +%s 2>/dev/null || echo "0"); ` +
	`uptime=$(awk -v n="$nowsec" -v b="$bootsec" 'BEGIN{if(n>0&&b>0)printf "%.0f",n-b}'); ` +
	`load=$(sysctl -n vm.loadavg 2>/dev/null | tr -d '{}'); ` +
	`cores=$(sysctl -n hw.logicalcpu 2>/dev/null || echo "1"); ` +
	`cpuraw=$(ps -A -o %cpu= 2>/dev/null | awk '{s+=$1} END{printf "%.0f",s}'); ` +
	`pagesize=$(sysctl -n hw.pagesize 2>/dev/null || echo "4096"); ` +
	`memsize=$(sysctl -n hw.memsize 2>/dev/null || echo "0"); ` +
	`mem=$(vm_stat 2>/dev/null | awk -v ps="$pagesize" -v total="$memsize" '/^Pages free:/{gsub(/[^0-9]/,"",$NF);free=$NF+0} /^Pages speculative:/{gsub(/[^0-9]/,"",$NF);spec=$NF+0} /^Pages inactive:/{gsub(/[^0-9]/,"",$NF);inact=$NF+0} /^Pages purgeable:/{gsub(/[^0-9]/,"",$NF);purg=$NF+0} END{used=int((total-(free+spec+inact+purg)*ps)/1048576); t=int(total/1048576); if(total>0)printf "%d %d",used,t}'); ` +
	`swapraw=$(sysctl vm.swapusage 2>/dev/null); ` +
	`swaptotal=$(echo "$swapraw" | awk '{for(i=1;i<=NF;i++){if($i=="total"&&$(i+1)=="="){v=$(i+2);m=1;if(v~/G/)m=1024;gsub(/[MmGg]/,"",v);st=v*m}};printf "%.0f",st+0}'); ` +
	`swapused=$(echo "$swapraw" | awk '{for(i=1;i<=NF;i++){if($i=="used"&&$(i+1)=="="){v=$(i+2);m=1;if(v~/G/)m=1024;gsub(/[MmGg]/,"",v);su=v*m}};printf "%.0f",su+0}'); ` +
	`swap="$swapused $swaptotal"; ` +
	`disk=$(df -kP / 2>/dev/null | awk 'NR==2{printf "%.1f %.1f",$3/1048576,$2/1048576}'); ` +
	`printf "MODE:darwin|HOST:%s|OS:%s|KERNEL:%s|UPTIME:%s|LOAD:%s|CORES:%s|CPURAW:%s|MEM:%s|SWAP:%s|DISK:%s\n" ` +
	`"$host" "$osname" "$kernel" "$uptime" "$load" "$cores" "$cpuraw" "$mem" "$swap" "$disk"`

// tmuxSessionsCommand lists sessions with the original's tab-separated
// fields, falling back to the plain list on an older tmux. A missing server
// is a normal empty list, so its diagnostic lines are allowed through and the
// parser drops them; only a missing tmux becomes a typed reason.
func tmuxSessionsCommand() string {
	// tmux does not expand \t inside -F, so shell printf turns the separators
	// into real tabs before tmux sees the format.
	return `printf "%s\n" "__NC_TMUX_BEGIN__"; ` +
		`if command -v tmux >/dev/null 2>&1; then ` +
		`_nc_format=$(printf '#{session_name}\t#{session_windows}\t#{session_attached}\t#{session_created}'); ` +
		`tmux list-sessions -F "$_nc_format" 2>&1 ` +
		`|| tmux list-sessions 2>&1 || true; ` +
		`else printf "` + markerUnavailable + `=tmux\n"; fi; ` +
		`printf "%s\n" "__NC_TMUX_END__"`
}

// containerListCommand lists containers and images as JSON lines through the
// selected engine. Each call's failure text is captured into its own marker
// section, so permission denied, a stopped daemon, and an ordinary error
// become distinct typed reasons instead of an empty live list.
func containerListCommand(runtime ContainerRuntime) string {
	bin := runtime.Binary()
	return `printf "%s\n" "__NC_DOCKER_BEGIN__"; ` +
		`if command -v ` + bin + ` >/dev/null 2>&1; then ` +
		`printf "%s\n" "__NC_DOCKER_CONTAINERS__"; ` +
		`_nc_out=$(` + bin + ` ps -a --format '{{json .}}' 2>&1); _nc_status=$?; ` +
		`if [ "$_nc_status" -eq 0 ]; then printf "%s\n" "$_nc_out"; ` +
		`else printf "%s\n" "__NC_DOCKER_ERROR_BEGIN__"; printf "%s\n" "$_nc_out"; ` +
		`printf "%s\n" "__NC_DOCKER_ERROR_END__"; fi; ` +
		`printf "%s\n" "__NC_DOCKER_IMAGES__"; ` +
		`_nc_out=$(` + bin + ` images --format '{{json .}}' 2>&1); _nc_status=$?; ` +
		`if [ "$_nc_status" -eq 0 ]; then printf "%s\n" "$_nc_out"; ` +
		`else printf "%s\n" "__NC_DOCKER_ERROR_BEGIN__"; printf "%s\n" "$_nc_out"; ` +
		`printf "%s\n" "__NC_DOCKER_ERROR_END__"; fi; ` +
		`else printf "` + markerUnavailable + `=` + bin + `\n"; fi; ` +
		`printf "%s\n" "__NC_DOCKER_END__"`
}

// dockerListCommand is the Docker-only form kept for callers and tests that
// predate the runtime switcher.
func dockerListCommand() string {
	return containerListCommand(RuntimeDocker)
}

// gpuCommand queries every NVIDIA device and its driver version. A Host
// without the tool prints no device lines, which the parser reports as the
// normal empty state.
func gpuCommand() string {
	return `printf "%s\n" "__NC_GPU_BEGIN__"; ` +
		`if command -v nvidia-smi >/dev/null 2>&1; then ` +
		`printf "%s\n" "__NC_NVIDIA__"; ` +
		`nvidia-smi --query-gpu=index,uuid,name,utilization.gpu,memory.used,memory.total,` +
		`temperature.gpu,power.draw,power.limit,fan.speed,driver_version ` +
		`--format=csv,noheader,nounits 2>/dev/null || true; ` +
		`fi; ` +
		`printf "%s\n" "__NC_GPU_END__"`
}

// commandFor returns the fixed sample command for tab. Container and
// Kubernetes samples depend on the selected engine, namespace, and the Host's
// kubeconfig; an invalid namespace is a typed error rather than a substituted
// command.
func commandFor(tab Tab, runtime ContainerRuntime, namespace string) (string, error) {
	switch tab {
	case TabProcesses:
		return processesCommand(), nil
	case TabPorts:
		return portsCommand(), nil
	case TabServices:
		return servicesCommand(), nil
	case TabTmux:
		return tmuxSessionsCommand(), nil
	case TabDocker:
		return containerListCommand(runtime), nil
	case TabKubernetes:
		return kubernetesListCommand(namespace)
	case TabGPU:
		return gpuCommand(), nil
	default:
		return overviewCommand(), nil
	}
}

// allowedSignals is the original's set. Numeric equivalents are normalized
// to their names before the command is built.
var allowedSignals = map[string]string{
	"TERM": "TERM", "KILL": "KILL", "STOP": "STOP", "CONT": "CONT",
	"HUP": "HUP", "INT": "INT", "USR1": "USR1", "USR2": "USR2",
	"1": "HUP", "2": "INT", "9": "KILL", "15": "TERM", "18": "CONT", "19": "STOP",
}

// SignalCommand validates pid and signal and returns the exact command the
// confirmation names and the service runs.
func SignalCommand(pid int, signal string) (string, error) {
	if pid <= 0 {
		return "", &Error{Reason: ReasonInternal, Cause: fmt.Errorf("invalid pid: %d", pid)}
	}
	name, ok := allowedSignals[strings.ToUpper(strings.TrimSpace(signal))]
	if !ok {
		return "", &Error{Reason: ReasonInternal,
			Cause: fmt.Errorf("invalid signal: %q", signal)}
	}
	if name == "KILL" {
		return "kill -9 " + strconv.Itoa(pid), nil
	}
	if name == "TERM" {
		return "kill -15 " + strconv.Itoa(pid), nil
	}
	return "kill -s " + name + " " + strconv.Itoa(pid), nil
}

// sanitizeUnitName accepts the original's systemd unit character set.
func sanitizeUnitName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 256 {
		return "", &Error{Reason: ReasonInternal, Cause: fmt.Errorf("invalid unit name: %q", name)}
	}
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == ':', r == '.', r == '_', r == '@', r == '-':
		default:
			return "", &Error{Reason: ReasonInternal,
				Cause: fmt.Errorf("invalid unit name: %q", name)}
		}
	}
	return trimmed, nil
}

// ServiceCommand validates a unit action and returns the exact command the
// confirmation names and the service runs.
func ServiceCommand(unit string, action ServiceAction, scope Scope) (string, error) {
	name, err := sanitizeUnitName(unit)
	if err != nil {
		return "", err
	}
	switch action {
	case ServiceStart, ServiceStop, ServiceRestart:
	default:
		return "", &Error{Reason: ReasonInternal,
			Cause: fmt.Errorf("invalid service action: %q", action)}
	}
	scopeFlag := ""
	if scope == ScopeUser {
		scopeFlag = "--user "
	}
	return "systemctl " + scopeFlag + string(action) + " " + shellQuote(name), nil
}

// shellQuote single-quotes a value for the remote POSIX shell.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// sanitizeTmuxSessionName accepts the original's length bound and rejects the
// characters tmux uses to separate a session target from a window and pane.
func sanitizeTmuxSessionName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 64 {
		return "", &Error{Reason: ReasonInternal, Cause: fmt.Errorf("invalid session name: %q", name)}
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f || r == ':' || r == '.' {
			return "", &Error{Reason: ReasonInternal,
				Cause: fmt.Errorf("invalid session name: %q", name)}
		}
	}
	return trimmed, nil
}

// TmuxCreateCommand validates name and returns the detached new-session
// command the surface runs.
func TmuxCreateCommand(name string) (string, error) {
	session, err := sanitizeTmuxSessionName(name)
	if err != nil {
		return "", err
	}
	return "tmux new-session -d -s " + shellQuote(session), nil
}

// TmuxKillCommand validates name and returns the kill-session command.
func TmuxKillCommand(name string) (string, error) {
	session, err := sanitizeTmuxSessionName(name)
	if err != nil {
		return "", err
	}
	return "tmux kill-session -t " + shellQuote(session), nil
}

// TmuxAttachCommand returns the interactive command sent to a terminal Tab.
// The clear sequence and exec match the original so the attached client owns
// the terminal without a shell prompt above it.
func TmuxAttachCommand(name string) (string, error) {
	session, err := sanitizeTmuxSessionName(name)
	if err != nil {
		return "", err
	}
	return `printf '\033[H\033[2J\033[3J'; exec tmux attach -t ` + shellQuote(session), nil
}

// DockerAction is one confirmed container action.
type DockerAction string

const (
	DockerStart  DockerAction = "start"
	DockerStop   DockerAction = "stop"
	DockerRemove DockerAction = "remove"
)

// sanitizeDockerID accepts the original's container-id character set.
func sanitizeDockerID(id string) (string, error) {
	var builder strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			builder.WriteRune(r)
			if builder.Len() == 64 {
				break
			}
		}
	}
	safe := builder.String()
	if safe == "" {
		return "", &Error{Reason: ReasonInternal, Cause: fmt.Errorf("invalid container id: %q", id)}
	}
	return safe, nil
}

// ContainerActionCommand validates the target and action and returns the
// exact command the confirmation names and the service runs. The selected
// engine is the executable, so Docker, Podman, and nerdctl share one shape.
func ContainerActionCommand(runtime ContainerRuntime, id string,
	action DockerAction) (string, error) {
	safe, err := sanitizeDockerID(id)
	if err != nil {
		return "", err
	}
	bin := runtime.Binary()
	switch action {
	case DockerStart:
		return bin + " start " + safe, nil
	case DockerStop:
		return bin + " stop " + safe, nil
	case DockerRemove:
		// The original's remove is a forced removal; a stopped or running
		// container leaves the same way.
		return bin + " rm -f " + safe, nil
	default:
		return "", &Error{Reason: ReasonInternal,
			Cause: fmt.Errorf("invalid container action: %q", action)}
	}
}

// DockerActionCommand is the Docker-only form kept for callers and tests that
// predate the runtime switcher.
func DockerActionCommand(id string, action DockerAction) (string, error) {
	return ContainerActionCommand(RuntimeDocker, id, action)
}

// ContainerInspectCommand returns the inspect command for id.
func ContainerInspectCommand(runtime ContainerRuntime, id string) (string, error) {
	safe, err := sanitizeDockerID(id)
	if err != nil {
		return "", err
	}
	return runtime.Binary() + " inspect " + safe, nil
}

// DockerInspectCommand is the Docker-only form.
func DockerInspectCommand(id string) (string, error) {
	return ContainerInspectCommand(RuntimeDocker, id)
}

// MaxDockerLogTail is the largest bounded log tail the surface may request.
const MaxDockerLogTail = 1000

// DefaultDockerLogTail matches the original's `--tail 200`.
const DefaultDockerLogTail = 200

// ContainerLogsCommand returns a bounded, non-following logs command.
func ContainerLogsCommand(runtime ContainerRuntime, id string, tail int) (string, error) {
	safe, err := sanitizeDockerID(id)
	if err != nil {
		return "", err
	}
	if tail <= 0 {
		tail = DefaultDockerLogTail
	}
	if tail > MaxDockerLogTail {
		tail = MaxDockerLogTail
	}
	return runtime.Binary() + " logs --tail " + strconv.Itoa(tail) + " " + safe, nil
}

// DockerLogsCommand is the Docker-only form.
func DockerLogsCommand(id string, tail int) (string, error) {
	return ContainerLogsCommand(RuntimeDocker, id, tail)
}
