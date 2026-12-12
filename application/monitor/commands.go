package monitor

import domainmonitor "github.com/mslxl/natcatty/domain/monitor"

// The metric commands mirror the original Electron bridge's getServerStats
// command shapes: Linux reads /proc, macOS uses sysctl/vm_stat/ps/netstat, and
// an unknown operating system reports itself unsupported instead of polling
// forever. Both variants emit the same pipe-separated labels, so one parser
// serves them.
//
// The Linux disk table is a separate exec because Dropbear rejects command
// requests above 9000 bytes and closes the whole transport; keeping the large
// parser out of the stats request preserves the interactive channel.

// latencyMarker prefixes the stats reply. The service measures its own
// command round trip; the marker keeps a shell that echoes before the first
// command from shifting the labels.
const latencyMarker = "NC_LATENCY_MARK"

// macOSStatsCommand mirrors the original: a fast ps-based CPU estimate, memory
// pages from vm_stat, swap from sysctl, root and /Volumes capacities from
// df, and link-level byte counters from netstat.
const macOSStatsCommand = `cores=$(sysctl -n hw.logicalcpu 2>/dev/null || echo "1"); ` +
	`pagesize=$(sysctl -n hw.pagesize 2>/dev/null || echo "4096"); ` +
	`memsize=$(sysctl -n hw.memsize 2>/dev/null || echo "0"); ` +
	`cpupct=$(ps -A -o %cpu= 2>/dev/null | awk -v c="$cores" '{s+=$1} END{if(c<=0)c=1;s=s/c;if(s<0)s=0;if(s>100)s=100;printf "%.0f",s}'); ` +
	`vmmem=$(vm_stat 2>/dev/null | awk -v ps="$pagesize" '/^Pages free:/{gsub(/[^0-9]/,"",$NF);free=$NF+0} /^Pages speculative:/{gsub(/[^0-9]/,"",$NF);spec=$NF+0} /^Pages inactive:/{gsub(/[^0-9]/,"",$NF);inact=$NF+0} /^Pages purgeable:/{gsub(/[^0-9]/,"",$NF);purg=$NF+0} END{mfree=int((free+spec)*ps/1024/1024);mcached=int((inact+purg)*ps/1024/1024);printf "%d %d",mfree,mcached}'); ` +
	`memtotal=$(echo "$memsize" | awk '{printf "%d",$1/1024/1024}'); ` +
	`memfree=$(echo "$vmmem" | awk '{print $1}'); ` +
	`memcached=$(echo "$vmmem" | awk '{print $2}'); ` +
	`swapraw=$(sysctl vm.swapusage 2>/dev/null); ` +
	`swaptotal=$(echo "$swapraw" | awk '{for(i=1;i<=NF;i++){if($i=="total"&&$(i+1)=="="){v=$(i+2);m=1;if(v~/G/)m=1024;gsub(/[MmGg]/,"",v);st=v*m}};printf "%.0f",st+0}'); ` +
	`swapused=$(echo "$swapraw" | awk '{for(i=1;i<=NF;i++){if($i=="used"&&$(i+1)=="="){v=$(i+2);m=1;if(v~/G/)m=1024;gsub(/[MmGg]/,"",v);su=v*m}};printf "%.0f",su+0}'); ` +
	`swapfree=$(echo "$swaptotal $swapused" | awk '{printf "%.0f",$1-$2}'); ` +
	`mounts=$(mount 2>/dev/null || true); ` +
	domainmonitor.DarwinDisksAssignment + `; ` +
	domainmonitor.DarwinNetworkAssignment + `; ` +
	`hostname_value=$(hostname 2>/dev/null || uname -n 2>/dev/null || echo ""); ` +
	`osname=$(printf "%s %s" "$(sw_vers -productName 2>/dev/null)" "$(sw_vers -productVersion 2>/dev/null)" | sed 's/[[:space:]]*$//'); ` +
	`kernel=$(uname -r 2>/dev/null || echo ""); ` +
	`bootsec=$(sysctl -n kern.boottime 2>/dev/null | awk -F'[ ,]+' '{for(i=1;i<=NF;i++){if($i=="sec"){print $(i+2);exit}}}'); ` +
	`nowsec=$(date +%s 2>/dev/null || echo "0"); ` +
	`uptime=$(awk -v n="$nowsec" -v b="$bootsec" 'BEGIN{if(n>0&&b>0)printf "%.0f",n-b}'); ` +
	`loadavg=$(sysctl -n vm.loadavg 2>/dev/null | tr -d '{}' | awk '{print $1" "$2" "$3}'); ` +
	`echo "CPU:$cpupct|CORES:$cores|MEMINFO:$memtotal $memfree 0 $memcached $swaptotal $swapfree|DISKS:$disks|NET:$net|HOST:$hostname_value|OS:$osname|KERNEL:$kernel|UPTIME:$uptime|LOAD:$loadavg"`

// linuxStatsCommand mirrors the original's raw-counter design: overall and
// per-core CPU leave the delta to the client so the first sample is not a
// fabricated average.
const linuxStatsCommand = `cores=$(nproc 2>/dev/null || grep -c "^processor" /proc/cpuinfo 2>/dev/null || echo "1"); ` +
	`cpuraw=$(awk '/^cpu / {total=0; for(i=2;i<=NF;i++) total+=$i; printf "%d %d", total, $5}' /proc/stat 2>/dev/null || echo ""); ` +
	`percoreraw=$(awk '/^cpu[0-9]/ {total=0; for(i=2;i<=NF;i++) total+=$i; printf "%d:%d,", total, $5}' /proc/stat 2>/dev/null | sed 's/,$//' || echo ""); ` +
	`meminfo=$(awk '/^MemTotal:/{t=$2} /^MemFree:/{f=$2} /^Buffers:/{b=$2} /^Cached:/{c=$2} /^SReclaimable:/{s=$2} /^SwapTotal:/{st=$2} /^SwapFree:/{sf=$2} END{printf "%d %d %d %d %d %d", t/1024, f/1024, b/1024, (c+s)/1024, st/1024, sf/1024}' /proc/meminfo 2>/dev/null || echo ""); ` +
	domainmonitor.LinuxNetworkAssignment + `; ` +
	`hostname_value=$(hostname 2>/dev/null || uname -n 2>/dev/null || echo ""); ` +
	`osname=$(awk -F= '/^PRETTY_NAME=/{gsub(/"/,"",$2);print $2;exit}' /etc/os-release 2>/dev/null || uname -s 2>/dev/null || echo ""); ` +
	`kernel=$(uname -r 2>/dev/null || echo ""); ` +
	`uptime=$(awk '{printf "%.0f",$1}' /proc/uptime 2>/dev/null || echo ""); ` +
	`loadavg=$(awk '{print $1" "$2" "$3}' /proc/loadavg 2>/dev/null || echo ""); ` +
	domainmonitor.NVIDIAGPUAssignment + `; ` +
	`echo "CPURAW:$cpuraw|CORES:$cores|PERCORERAW:$percoreraw|MEMINFO:$meminfo|NET:$net|GPU:$gpustat|HOST:$hostname_value|OS:$osname|KERNEL:$kernel|UPTIME:$uptime|LOAD:$loadavg"`

// statsCommand returns the remote command for one stats sample.
func statsCommand() string {
	return `printf "` + latencyMarker + `|"; ostype=$(uname -s 2>/dev/null || echo "Unknown"); ` +
		`if [ "$ostype" = "Darwin" ]; then ` + macOSStatsCommand + `; ` +
		`elif [ "$ostype" = "Linux" ]; then ` + linuxStatsCommand + `; ` +
		`else echo "UNSUPPORTED_OS:$ostype"; fi`
}

func diskCommand() string { return domainmonitor.LinuxDiskCommand }
