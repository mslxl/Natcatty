package monitor

// NVIDIAGPUAssignment samples one line per NVIDIA device, comma separated, with
// utilization, VRAM used, VRAM total, and the device name. A Host without
// nvidia-smi, or without timeout, reports an empty GPU and the UI hides the
// metric.
const NVIDIAGPUAssignment = `gpustat=$(gpucsv=$(timeout -s KILL 2 nvidia-smi --query-gpu=utilization.gpu,memory.used,memory.total,name --format=csv,noheader,nounits 2>/dev/null) && printf '%s\n' "$gpucsv" | awk -F', *' 'NF >= 4 {u=$1; mu=$2; mt=$3; name=$4; for(i=5;i<=NF;i++) name=name ", " $i; if(u !~ /^[0-9]+$/) u="N/A"; if(mu !~ /^[0-9]+$/) mu="N/A"; if(mt !~ /^[0-9]+$/) mt="N/A"; printf "%s %s %s %s,", u, mu, mt, name}' 2>/dev/null | sed 's/,$//' || echo "")`

const DarwinDisksAssignment = `disks=$({ printf "%s\n" "$mounts"; printf "__NETCATTY_DF__\n"; df -kP 2>/dev/null; } | awk '$0=="__NETCATTY_DF__"{in_df=1;next} !in_df{if(index($1,"/dev/disk")==1&&(index($0,"(apfs,")||index($0,"(apfs)"))){key=$1;sub(/s[0-9].*$/,"",key);capacity[$1]="apfs:" key}next} $1=="Filesystem"{next} index($1,"/dev/")==1{m=$6;if(m=="/"||index(m,"/Volumes/")==1){t=$2/1048576;key=(($1 in capacity)?capacity[$1]:$1);if(key~/^apfs:/){u=($2-$4)/1048576;p=(t>0?int(u*100/t+0.5):0)}else{u=$3/1048576;p=$5;gsub(/%/,"",p)}printf "%s:%.6f:%.6f:%s:%s,",m,u,t,p,key}}' | sed 's/,$//')`

const DarwinNetworkAssignment = `net=$(netstat -ibn 2>/dev/null | awk 'NR==1{for(i=1;i<=NF;i++){if($i=="Ibytes")ib=i;if($i=="Obytes")ob=i}next} ib&&ob&&$1~/^[[:alpha:]]/&&$1!~/^lo/&&$0~/<Link#/{name=$1;gsub(/[*]/,"",name);rx=$(ib)+0;tx=$(ob)+0;if(rx>0||tx>0){seen[name]=sprintf("%.0f:%.0f",rx,tx)}} END{for(name in seen)printf "%s:%s,",name,seen[name]}' | sed 's/,$//')`

const LinuxNetworkAssignment = `net=$(cat /proc/net/dev 2>/dev/null | awk 'NR>2 {gsub(/^[ \t]+/, ""); split($0, a, ":"); iface=a[1]; if(iface != "lo" && iface !~ /^veth/ && iface !~ /^docker/ && iface !~ /^br-/) {split(a[2], b); printf "%s:%s:%s,", iface, b[1], b[9]}}' | sed 's/,$//' || echo "")`

// These assignments can be embedded in another stats command to share the
// collectors without opening another SSH channel.
const LinuxOverviewDetails = linuxOverviewGPUs + `; ` + LinuxNetworkAssignment + `; ` +
	`printf "DETAILS:|NET:%s\n" "$net"`

const DarwinOverviewDetails = `mounts=$(mount 2>/dev/null || true); ` + DarwinDisksAssignment + `; ` +
	DarwinNetworkAssignment + `; printf "DETAILS:|NET:%s|DISKS:%s\n" "$net" "$disks"`

// linuxDiskAwk keeps local capacities, groups APFS-style shared capacities,
// derives a missing percentage, and drops network and FUSE quotas. It is the
// original parser without its comments.
const linuxDiskAwk = `awk '
	$0 == "__NETCATTY_DF__" { in_df = 1; next }
	!in_df {
		on_marker = index($0, " on ");
		if (on_marker > 1) {
			mount_rest = substr($0, on_marker + 4);
			type_marker = index(mount_rest, " type ");
			if (type_marker > 1) {
				mount_point = substr(mount_rest, 1, type_marker - 1);
				filesystem_type = substr(mount_rest, type_marker + 6);
				sub(/[[:space:]].*$/, "", filesystem_type);
				mount_filesystem_types[mount_point] = filesystem_type;
			}
		}
		next
	}
	$1 == "Filesystem" { has_type = ($2 == "Type"); next }
	NF > 0 {
		source = $1;
		if (has_type) {
			filesystem_type = $2; total_kb = $3; used_kb = $4; percent = $6; mount_point = $7;
		} else {
			filesystem_type = ""; total_kb = $2; used_kb = $3; percent = $5; mount_point = $6;
		}
		if ((filesystem_type == "" || filesystem_type == "-") && (mount_point in mount_filesystem_types)) {
			filesystem_type = mount_filesystem_types[mount_point];
		}
		if (mount_point == "") next;
		if (source ~ /^\/dev\/loop/ && mount_point != "/") next;
		if (mount_point != "/" && mount_point ~ /^\/(etc|proc|sys|dev|snap)(\/|$)/) next;
		if (mount_point != "/" && source ~ /^(overlay|overlayfs)(\/|$|:)/) next;
		fstype = tolower(filesystem_type); source_lower = tolower(source);
		is_network_or_fuse = 0;
		if (fstype ~ /^fuse\.(rclone|sshfs|s3fs|gcsfuse|ufs|mergerfs|unionfs|unionfs-fuse|ceph|ceph-fuse|cephfs|glusterfs)$/) is_network_or_fuse = 1;
		if (fstype ~ /clouddrive/) is_network_or_fuse = 1;
		if (fstype ~ /^(fuse|rclone|sshfs|s3fs|gcsfuse|mergerfs|unionfs|unionfs-fuse|nfs|nfs4|cifs|smb|smb3|smbfs|afs|ceph|cephfs|glusterfs)$/) is_network_or_fuse = 1;
		if ((filesystem_type == "" || filesystem_type == "-") && source_lower ~ /clouddrive/) is_network_or_fuse = 1;
		if ((filesystem_type == "" || filesystem_type == "-") && source_lower ~ /^(fuse|fuse\..*|rclone|rclone:.*|sshfs|s3fs|gcsfuse|mergerfs|unionfs|unionfs-fuse|ceph|ceph-fuse|cephfs|gluster|glusterfs|ufs)$/) is_network_or_fuse = 1;
		if ((filesystem_type == "" || filesystem_type == "-") && source_lower ~ /^\/\//) is_network_or_fuse = 1;
		if ((filesystem_type == "" || filesystem_type == "-") && source_lower !~ /^(apfs|overlay|overlayfs):/ && source_lower ~ /^([a-z0-9._-]+|\[[0-9a-f:]+(%[a-z0-9._-]+)?\]):\//) is_network_or_fuse = 1;
		if (is_network_or_fuse) next;
		pseudo_type = (fstype != "" && fstype != "-") ? fstype : source_lower;
		if (mount_point != "/" && pseudo_type ~ /^(tmpfs|shm|devtmpfs|udev|none|proc|sysfs|cgroup|cgroup2|devpts|mqueue|hugetlbfs|debugfs|tracefs|securityfs|pstore|bpf|fusectl|configfs|ramfs|rpc_pipefs|binfmt_misc|efivarfs)$/) next;
		total = total_kb / 1048576; used = used_kb / 1048576;
		if (total <= 0) next;
		gsub(/%/, "", percent);
		if (percent !~ /^[0-9]+$/) percent = int(used * 100 / total + 0.5);
		metadata = source;
		if (filesystem_type != "" && filesystem_type != "-") metadata = "fs=" filesystem_type ":" source;
		printf "%s:%.6f:%.6f:%s:%s,", mount_point, used, total, percent, metadata;
	}
'`

const linuxDiskTable = `{ LC_ALL=C mount 2>/dev/null; printf "%s\n" "__NETCATTY_DF__"; LC_ALL=C df -kPT 2>/dev/null || LC_ALL=C df -kP 2>/dev/null; }`
const linuxDiskRoot = `{ LC_ALL=C mount 2>/dev/null; printf "%s\n" "__NETCATTY_DF__"; LC_ALL=C df -kPT / 2>/dev/null || LC_ALL=C df -kP / 2>/dev/null; }`

// linuxDiskstatsAssignment samples /proc/diskstats for whole, hardware-backed
// block devices: /sys/block lists no partitions, and requiring a device link
// drops stacked dm/md/loop/zram layers that would double-count the same I/O.
// Each entry carries the remote uptime so rates use one clock, and read and
// written sector counters (fields 6 and 10); block-stat sectors are 512 bytes.
const linuxDiskstatsAssignment = `diskio=$(if [ -r /proc/uptime ] && [ -r /proc/diskstats ]; then ` +
	`awk '{printf "%s;",$1}' /proc/uptime; ` +
	`for d in /sys/block/*; do [ -e "$d/device" ] || continue; n=${d##*/}; ` +
	`awk -v n="$n" '$3 == n {printf "%s:%s:%s,", n, $6, $10}' /proc/diskstats; done; fi)`

// LinuxDiskCommand keeps the capacity and disk I/O probe in its own request
// so the main stats request stays below Dropbear's exec limit.
const LinuxDiskCommand = `disks=$( { ` + linuxDiskTable + `; } | ` + linuxDiskAwk + ` | sed 's/,$//' ); ` +
	`[ -n "$disks" ] || disks=$( { ` + linuxDiskRoot + `; } | ` + linuxDiskAwk + ` | sed 's/,$//' ); ` +
	linuxDiskstatsAssignment + `; ` +
	`echo "DISKS:$disks|DISKIO:$diskio"`
