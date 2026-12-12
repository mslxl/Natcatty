package monitor

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

type NetworkInterface struct {
	Name             string
	RxBytes          uint64
	TxBytes          uint64
	RxBytesPerSecond float64
	TxBytesPerSecond float64
}

type OverviewDetails struct {
	Disks      []Disk
	DiskIO     []DiskIO
	Interfaces []NetworkInterface
	GPUs       []OverviewGPU
	Rx         float64
	Tx         float64
}

// OverviewSampler keeps the network and disk counter baselines for one run.
type OverviewSampler struct {
	at      time.Time
	network map[string]NetworkCounter
	diskIO  *DiskIOCounters
}

func (s *OverviewSampler) Sample(stdout, diskStdout string, at time.Time) OverviewDetails {
	details := OverviewDetails{GPUs: parseOverviewGPUs(stdout)}
	var network []NetworkCounter
	var diskIO *DiskIOCounters
	var metrics, diskMetrics string
	for line := range strings.SplitSeq(stdout, "\n") {
		if value, ok := strings.CutPrefix(line, "DETAILS:|"); ok {
			metrics = strings.TrimSpace(value)
			break
		}
	}
	for line := range strings.SplitSeq(diskStdout, "\n") {
		if strings.HasPrefix(line, "DISKS:") {
			diskMetrics = strings.TrimSpace(line)
			break
		}
	}
	for field := range strings.SplitSeq(metrics+"|"+diskMetrics, "|") {
		key, value, _ := strings.Cut(field, ":")
		switch key {
		case "NET":
			network = ParseNetwork(value)
		case "DISKS":
			details.Disks = ParseDisks(value)
		case "DISKIO":
			diskIO = ParseDiskIO(value)
		}
	}
	elapsed := at.Sub(s.at).Seconds()
	details.Rx, details.Tx = math.NaN(), math.NaN()
	next := make(map[string]NetworkCounter, len(network))
	for _, counter := range network {
		iface := NetworkInterface{
			Name: counter.Name, RxBytes: counter.Rx, TxBytes: counter.Tx,
			RxBytesPerSecond: math.NaN(), TxBytesPerSecond: math.NaN(),
		}
		if before, ok := s.network[counter.Name]; ok {
			iface.RxBytesPerSecond, iface.TxBytesPerSecond = counter.Rates(before, elapsed)
			details.Rx = addRate(details.Rx, iface.RxBytesPerSecond)
			details.Tx = addRate(details.Tx, iface.TxBytesPerSecond)
		}
		details.Interfaces = append(details.Interfaces, iface)
		next[counter.Name] = counter
	}
	sort.Slice(details.Interfaces, func(i, j int) bool {
		return details.Interfaces[i].Name < details.Interfaces[j].Name
	})
	details.DiskIO = DiskIORates(diskIO, s.diskIO)
	s.at, s.network, s.diskIO = at, next, diskIO
	return details
}

func addRate(sum, rate float64) float64 {
	if !Valid(rate) {
		return sum
	}
	if !Valid(sum) {
		return rate
	}
	return sum + rate
}

type NetworkCounter struct {
	Name string
	Rx   uint64
	Tx   uint64
}

// diskSectors is one device's accumulated sector counters. Linux block stat
// sectors are always 512 bytes, whatever the device's sector size.
type diskSectors struct {
	read  uint64
	write uint64
}

// DiskIOCounters is one diskstats reading with the remote uptime it was taken
// at. The remote time is the delta baseline: two samples close together must
// not look idle because their local round trips differed.
type DiskIOCounters struct {
	uptimeSeconds float64
	devices       map[string]diskSectors
}

func ParseNetwork(text string) []NetworkCounter {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var counters []NetworkCounter
	for _, entry := range strings.Split(text, ",") {
		fields := strings.SplitN(entry, ":", 3)
		if len(fields) != 3 {
			continue
		}
		rx, okRx := parseUint(fields[1])
		tx, okTx := parseUint(fields[2])
		if !okRx || !okTx {
			continue
		}
		counters = append(counters, NetworkCounter{Name: fields[0], Rx: rx, Tx: tx})
	}
	return counters
}

func ParseDisks(text string) []Disk {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var disks []Disk
	for _, entry := range strings.Split(text, ",") {
		fields := strings.SplitN(entry, ":", 5)
		if len(fields) < 4 {
			continue
		}
		used, okUsed := parseFloat(fields[1])
		total, okTotal := parseFloat(fields[2])
		if !okUsed || !okTotal || total <= 0 {
			continue
		}
		percent, okPercent := parseFloat(fields[3])
		if !okPercent {
			percent = used / total * 100
		}
		metadata := ""
		if len(fields) == 5 {
			metadata = strings.TrimSpace(fields[4])
		}
		disk := Disk{
			MountPoint:  fields[0],
			UsedGB:      used,
			TotalGB:     total,
			Percent:     clampPercent(percent),
			CapacityKey: metadata,
		}
		if strings.HasPrefix(metadata, "fs=") {
			separator := strings.Index(metadata, ":")
			if separator > 3 {
				disk.FilesystemType = strings.TrimSpace(metadata[3:separator])
				disk.CapacityKey = strings.TrimSpace(metadata[separator+1:])
			}
		}
		disks = append(disks, disk)
	}
	return disks
}

// ParseDiskIO parses the Linux diskstats reply: the remote uptime, then one
// name:readSectors:writeSectors entry per physical device. A malformed reply
// yields no counters, so a partial read never looks like a valid sample.
func ParseDiskIO(text string) *DiskIOCounters {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	parts := strings.SplitN(text, ";", 2)
	if len(parts) != 2 {
		return nil
	}
	uptime, ok := parseFloat(parts[0])
	if !ok || uptime < 0 {
		return nil
	}
	counters := &DiskIOCounters{uptimeSeconds: uptime, devices: make(map[string]diskSectors)}
	entries := strings.TrimSuffix(strings.TrimSpace(parts[1]), ",")
	if entries == "" {
		return counters
	}
	for _, entry := range strings.Split(entries, ",") {
		fields := strings.Split(entry, ":")
		if len(fields) != 3 {
			return nil
		}
		name := strings.TrimSpace(fields[0])
		read, okRead := parseUint(fields[1])
		write, okWrite := parseUint(fields[2])
		if name == "" || !okRead || !okWrite {
			return nil
		}
		counters.devices[name] = diskSectors{read: read, write: write}
	}
	return counters
}

// DiskIORates derives each device's throughput between two readings. A device
// missing from the previous reading, or whose counters went backwards, keeps
// NaN instead of reporting a fabricated rate; the first sample has no rates at
// all.
func DiskIORates(current, previous *DiskIOCounters) []DiskIO {
	if current == nil || len(current.devices) == 0 {
		return nil
	}
	names := make([]string, 0, len(current.devices))
	for name := range current.devices {
		names = append(names, name)
	}
	sort.Strings(names)
	elapsed := math.NaN()
	if previous != nil && current.uptimeSeconds > previous.uptimeSeconds {
		elapsed = current.uptimeSeconds - previous.uptimeSeconds
	}
	devices := make([]DiskIO, 0, len(names))
	for _, name := range names {
		reading := current.devices[name]
		entry := DiskIO{
			Device:              name,
			ReadBytesPerSecond:  math.NaN(),
			WriteBytesPerSecond: math.NaN(),
		}
		if previous != nil && !math.IsNaN(elapsed) {
			if before, ok := previous.devices[name]; ok &&
				reading.read >= before.read && reading.write >= before.write {
				entry.ReadBytesPerSecond = float64(reading.read-before.read) * 512 / elapsed
				entry.WriteBytesPerSecond = float64(reading.write-before.write) * 512 / elapsed
			}
		}
		devices = append(devices, entry)
	}
	return devices
}

func ParseGPU(text string) []GPU {
	var gpus []GPU
	for _, entry := range strings.Split(text, ",") {
		fields := strings.Fields(entry)
		if len(fields) == 0 {
			continue
		}
		gpu := GPU{
			Utilization: math.NaN(),
			MemUsedMB:   math.NaN(),
			MemTotalMB:  math.NaN(),
		}
		if value, ok := parseFloat(fields[0]); ok {
			gpu.Utilization = clampPercent(value)
		}
		if len(fields) > 1 {
			if value, ok := parseFloat(fields[1]); ok {
				gpu.MemUsedMB = value
			}
		}
		if len(fields) > 2 {
			if value, ok := parseFloat(fields[2]); ok {
				gpu.MemTotalMB = value
			}
		}
		if len(fields) > 3 {
			gpu.Name = strings.Join(fields[3:], " ")
		}
		gpus = append(gpus, gpu)
	}
	return gpus
}

func (n NetworkCounter) Rates(before NetworkCounter, elapsed float64) (rx, tx float64) {
	rx, tx = math.NaN(), math.NaN()
	if elapsed > 0 {
		if n.Rx >= before.Rx {
			rx = float64(n.Rx-before.Rx) / elapsed
		}
		if n.Tx >= before.Tx {
			tx = float64(n.Tx-before.Tx) / elapsed
		}
	}
	return rx, tx
}

func parseFloat(text string) (float64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

func parseUint(text string) (uint64, bool) {
	value, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64)
	return value, err == nil
}
