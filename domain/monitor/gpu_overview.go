package monitor

import (
	"cmp"
	"encoding/csv"
	"math"
	"slices"
	"strings"
)

// The PCI inventory stays readable when a GPU is suspended. Sensor reads can
// resume a suspended device, and nvidia-smi's default query touches every card.
const linuxOverviewGPUs = `
(
set --
nvidia_suspended=0
for device in /sys/bus/pci/devices/*; do
	[ -r "$device/class" ] && IFS= read -r class < "$device/class" || continue
	case "$class" in 0x03*|0x1200*) ;; *) continue ;; esac
	[ -r "$device/vendor" ] && IFS= read -r vendor < "$device/vendor" || continue
	case "$class" in
		0x1200*) [ "$vendor" = 0x1002 ] && [ -d "$device/drm" ] || continue ;;
	esac
	state= asleep=0 busy= used= total=
	if [ -r "$device/power/runtime_status" ]; then
		IFS= read -r state < "$device/power/runtime_status"
	fi
	case "$state" in suspended|suspending|resuming) asleep=1 ;; esac
	case "$vendor:$asleep" in
		0x1002:0)
			[ ! -r "$device/gpu_busy_percent" ] || IFS= read -r busy < "$device/gpu_busy_percent"
			[ ! -r "$device/mem_info_vram_used" ] || IFS= read -r used < "$device/mem_info_vram_used"
			[ ! -r "$device/mem_info_vram_total" ] || IFS= read -r total < "$device/mem_info_vram_total"
			;;
		0x10de:0) set -- "$@" "${device##*/}" ;;
		0x10de:1) nvidia_suspended=1 ;;
	esac
	printf 'PCI_GPU:%s\t%s\t%s\t%s\t%s\n' "${device##*/}" "$vendor" "$busy" "$used" "$total"
done
if command -v nvidia-smi >/dev/null 2>&1 && command -v timeout >/dev/null 2>&1; then
	fields=pci.bus_id,uuid,utilization.gpu,memory.used,memory.total,name
	{
		if [ "$nvidia_suspended" -eq 0 ]; then
			timeout -s KILL 2 nvidia-smi --query-gpu="$fields" --format=csv,noheader,nounits
		elif [ "$#" -gt 0 ]; then
			timeout -s KILL 2 sh -c '
				fields=$1; shift
				for address do
					nvidia-smi --id="$address" --query-gpu="$fields" --format=csv,noheader,nounits
				done
			' sh "$fields" "$@"
		fi
	} 2>/dev/null | sed '/^$/d; s/^/NVIDIA_GPU:/'
fi
)`

type OverviewGPU struct {
	ID         string
	PCIAddress string
	GPU
}

func parseOverviewGPUs(stdout string) []OverviewGPU {
	devices := make(map[string]OverviewGPU)
	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if text, ok := strings.CutPrefix(line, "PCI_GPU:"); ok {
			if gpu, ok := parsePCIGPU(text); ok {
				if _, exists := devices[gpu.ID]; !exists {
					devices[gpu.ID] = gpu
				}
			}
		} else if text, ok := strings.CutPrefix(line, "NVIDIA_GPU:"); ok {
			if gpu, ok := parseNVIDIAGPU(text); ok {
				devices[gpu.ID] = gpu
			}
		}
	}
	result := make([]OverviewGPU, 0, len(devices))
	for _, gpu := range devices {
		result = append(result, gpu)
	}
	slices.SortFunc(result, func(a, b OverviewGPU) int { return cmp.Compare(a.ID, b.ID) })
	return result
}

func parsePCIGPU(text string) (OverviewGPU, bool) {
	fields := strings.Split(text, "\t")
	if len(fields) != 5 || fields[0] == "" {
		return OverviewGPU{}, false
	}
	address := strings.ToLower(fields[0])
	gpu := OverviewGPU{
		ID: "pci:" + address, PCIAddress: address,
		GPU: GPU{Utilization: math.NaN(), MemUsedMB: math.NaN(), MemTotalMB: math.NaN()},
	}
	switch fields[1] {
	case "0x1002":
		gpu.Name = "AMD GPU"
		gpu.Utilization = gpuUtilizationField(fields[2])
		gpu.MemUsedMB = gpuMemoryField(fields[3]) / (1 << 20)
		gpu.MemTotalMB = gpuMemoryField(fields[4]) / (1 << 20)
	case "0x10de":
		gpu.Name = "NVIDIA GPU"
	case "0x8086":
		gpu.Name = "Intel GPU"
	}
	return gpu, true
}

func parseNVIDIAGPU(text string) (OverviewGPU, bool) {
	reader := csv.NewReader(strings.NewReader(text))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	fields, err := reader.Read()
	if err != nil || len(fields) < 6 {
		return OverviewGPU{}, false
	}
	address := strings.ToLower(strings.TrimSpace(fields[0]))
	var id string
	// NVML prints an eight-digit domain while Linux sysfs uses four.
	if len(address) == 16 {
		address = strings.TrimPrefix(address, "0000")
	}
	switch {
	case len(address) == 12 || len(address) == 16:
		id = "pci:" + address
	case strings.HasPrefix(fields[1], "GPU-"):
		id = "nvidia:" + fields[1]
		address = ""
	default:
		return OverviewGPU{}, false
	}
	return OverviewGPU{
		ID: id, PCIAddress: address,
		GPU: GPU{
			Name:        strings.TrimSpace(strings.Join(fields[5:], ", ")),
			Utilization: gpuUtilizationField(fields[2]),
			MemUsedMB:   gpuMemoryField(fields[3]),
			MemTotalMB:  gpuMemoryField(fields[4]),
		},
	}, true
}

func gpuUtilizationField(text string) float64 {
	if value, ok := parseFloat(text); ok && value >= 0 && value <= 100 {
		return value
	}
	return math.NaN()
}

func gpuMemoryField(text string) float64 {
	if value, ok := parseFloat(text); ok && value >= 0 {
		return value
	}
	return math.NaN()
}
