package systemoverview

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/mslxl/natcatty/application/sysmanager/core"
	domainmonitor "github.com/mslxl/natcatty/domain/monitor"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
)

const coreListMaxHeight float32 = 260

var networkColor = ui.Hex("#06B6D4")

// View draws the live overview in the scroll container owned by the surface.
func View(c *ui.Context, data core.Overview, m locales.Messages, t *ui.Theme) {
	memory := domainmonitor.PercentOf(data.MemUsedMB, data.MemTotalMB)
	disk := domainmonitor.PercentOf(data.DiskUsedGB, data.DiskTotalGB)
	network := sumRates(data.Rx, data.Tx)
	networkGauge := math.Min(100, math.Log10(network+1)*14)
	cores := m.SysManagerUnknown()
	if data.Cores > 0 {
		cores = m.SysManagerOverviewCores(data.Cores)
	}
	latency := m.SysManagerUnknown()
	if data.SSHResponseTime > 0 {
		latency = fmt.Sprintf("%.0f ms", data.SSHResponseTime.Seconds()*1000)
	}

	series := func(pick func(domainmonitor.Point) float64) []float64 {
		values := make([]float64, len(data.History))
		for i, point := range data.History {
			values[i] = pick(point.Point)
		}
		return values
	}
	ui.Column(c).FillWidth().MinWidth(0).Gap(12).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			pair(c, func() {
				metricCard(c, t, m.SysManagerOverviewCPU(), percent(data.CPUPercent, 0), cores,
					icons.Cpu, uitheme.SeriesCPU, data.CPUPercent, series(func(p domainmonitor.Point) float64 { return p.CPU }), 100)
			}, func() {
				detail := m.SysManagerOverviewUsedOf(memoryText(data.MemUsedMB), memoryText(data.MemTotalMB))
				metricCard(c, t, m.SysManagerOverviewMemory(), percent(memory, 0), detail,
					icons.MemoryStick, uitheme.SeriesMemory, memory, series(func(p domainmonitor.Point) float64 { return p.Memory }), 100)
			})
			pair(c, func() {
				detail := m.SysManagerOverviewUsedOf(storageText(data.DiskUsedGB), storageText(data.DiskTotalGB))
				metricCard(c, t, m.SysManagerOverviewDisk(), percent(disk, 0), detail,
					icons.HardDrive, uitheme.MonitorAttention, disk, series(func(p domainmonitor.Point) float64 { return p.Disk }), 100)
			}, func() {
				metricCard(c, t, m.MonitoringNetwork(), rateText(network), networkText(rateText(data.Rx), rateText(data.Tx)),
					icons.Network, networkColor, networkGauge, series(func(p domainmonitor.Point) float64 { return sumRates(p.Rx, p.Tx) }), 0)
			})
		})
		showGPUs(c, data, m, t)
		diskIO(c, data.DiskIO, m, t)
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			pair(c, func() { infoCard(c, t, m.SysManagerOverviewLoad(), loadText(data.LoadAverage)) },
				func() { infoCard(c, t, m.SysManagerOverviewUptime(), uptimeText(data.UptimeSeconds, m)) })
			pair(c, func() { infoCard(c, t, m.SysManagerOverviewOS(), data.OSName) },
				func() { infoCard(c, t, m.SysManagerOverviewKernel(), data.KernelRelease) })
			pair(c, func() {
				infoCard(c, t, m.SysManagerOverviewSwap(), m.SysManagerOverviewUsedOf(memoryText(data.SwapUsedMB), memoryText(data.SwapTotalMB)))
			}, func() { infoCard(c, t, m.SysManagerOverviewLatency(), latency) })
		})
		showCores(c, data, m, t)
		showDisks(c, data, m, t)
		showInterfaces(c, data, m, t)
		showProcesses(c, data, m, t)
	})
}

func pair(c *ui.Context, left, right func()) {
	ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(left)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(right)
	})
}

func infoCard(c *ui.Context, t *ui.Theme, label, value string) {
	if value == "" {
		value = "—"
	}
	kit.Card(c, false).Grow(1).FillWidth().MinWidth(0).Padding(8, 10).Gap(4).Background(t.Background).Children(func() {
		ui.Text(c, label).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
		ui.Text(c, value).FontSize(kit.M(c).Font.Footnote).FontWeight(500).SingleLine().Tooltip(value)
	})
}

func metricCard(c *ui.Context, t *ui.Theme, label, value, detail, icon string, color ui.Color,
	gauge float64, values []float64, scale float64) {
	card(c).Children(func() {
		metricReading(c, t, label, value, detail, icon, color, gauge, values, scale)
	})
}

func card(c *ui.Context) ui.Element {
	return kit.Card(c, false).Grow(1).FillWidth().MinWidth(0).Padding(10).Gap(6)
}

func metricReading(c *ui.Context, t *ui.Theme, label, value, detail, icon string, color ui.Color,
	gauge float64, values []float64, scale float64) {
	ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			heading(c, t, label, icon, color, true)
			ui.Text(c, value).FontSize(kit.M(c).Font.Title).FontWeight(600).Tooltip(value)
		})
		drawGauge(c, t, gauge, color)
	})
	muted(c, t, detail).Tooltip(detail)
	ui.Box(c).Grow(1).MinHeight(0)
	drawTrend(c, values, scale, color)
}

func drawGauge(c *ui.Context, t *ui.Theme, value float64, color ui.Color) {
	ui.Column(c).Size(38, 38).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		Draw(func(p *ui.Painter, r ui.Rect) {
			x, y := r.X+r.W/2, r.Y+r.H/2
			const radius float32 = 16
			p.StrokePath(new(ui.Path).Circle(x, y, radius), 4, kit.Subtle(t))
			if !domainmonitor.Valid(value) || value <= 0 {
				return
			}
			if value >= 100 {
				p.StrokePath(new(ui.Path).Circle(x, y, radius), 4, color)
				return
			}
			arc := new(ui.Path).MoveTo(x, y-radius)
			steps := int(math.Ceil(value / 2))
			endX, endY := x, y-radius
			for i := 1; i <= steps; i++ {
				angle := 2 * math.Pi * value * float64(i) / (100 * float64(steps))
				endX = x + radius*float32(math.Sin(angle))
				endY = y - radius*float32(math.Cos(angle))
				arc.LineTo(endX, endY)
			}
			p.StrokePath(arc, 4, color)
			p.FillPath(new(ui.Path).Circle(x, y-radius, 2), color)
			p.FillPath(new(ui.Path).Circle(endX, endY, 2), color)
		}).Children(func() {
		ui.Text(c, percent(value, 0)).FontSize(kit.M(c).Font.Caption2).FontWeight(600)
	})
}

func drawTrend(c *ui.Context, values []float64, scale float64, color ui.Color) {
	ui.Box(c).FillWidth().Height(32).Draw(func(p *ui.Painter, r ui.Rect) {
		if len(values) == 0 {
			return
		}
		if scale == 0 {
			scale = 1
			for _, value := range values {
				if domainmonitor.Valid(value) {
					scale = math.Max(scale, value)
				}
			}
		}
		xs, ys := make([]float32, len(values)), make([]float32, len(values))
		for i, value := range values {
			xs[i] = float32(i) / float32(max(1, len(values)-1))
			ys[i] = float32(math.NaN())
			if domainmonitor.Valid(value) {
				ys[i] = float32(max(0, min(1, value/scale)))
			}
		}
		r.Y += 2
		r.H -= 4
		if len(values) == 1 && domainmonitor.Valid(values[0]) {
			xs = append(xs, 1)
			ys = append(ys, ys[0])
		}
		p.FillPath(chart.Area(r, xs, nil, ys, chart.CurveLinear), color.Alpha(0.14))
		p.StrokePath(chart.Line(r, xs, ys, chart.CurveLinear), 2, color)
		for i, y := range ys {
			if math.IsNaN(float64(y)) {
				continue
			}
			missingBefore := i == 0 || math.IsNaN(float64(ys[i-1]))
			missingAfter := i == len(ys)-1 || math.IsNaN(float64(ys[i+1]))
			if missingBefore && missingAfter {
				p.FillPath(new(ui.Path).Circle(r.X+r.W*xs[i], r.Y+r.H*(1-y), 1.5), color)
			}
		}
	})
}

func section(c *ui.Context, t *ui.Theme, title, icon string, color ui.Color, detail string, body func()) {
	kit.Card(c, false).FillWidth().MinWidth(0).Padding(12).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			heading(c, t, title, icon, color, false)
			if detail != "" {
				muted(c, t, detail).NoWrap()
			}
		})
		body()
	})
}

func heading(c *ui.Context, t *ui.Theme, title, icon string, color ui.Color, compact bool) {
	size, textColor := kit.M(c).Font.Footnote, t.Text
	if compact {
		size, textColor = kit.M(c).Font.Caption, t.TextMuted
	}
	ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
		kit.IconSized(c, icon, kit.M(c).Icon.Small).TextColor(color).Shrink(0)
		ui.Text(c, title).FontSize(size).FontWeight(500).TextColor(textColor).SingleLine()
	})
}

func showCores(c *ui.Context, data core.Overview, m locales.Messages, t *ui.Theme) {
	detail := ""
	if len(data.LoadAverage) > 0 && data.Cores > 0 {
		detail = m.SysManagerOverviewLoad() + " " + percent(domainmonitor.PercentOf(data.LoadAverage[0], float64(data.Cores)), 0)
	}
	section(c, t, m.SysManagerOverviewCPUCores(), icons.Cpu, uitheme.SeriesCPU, detail, func() {
		if len(data.CPUPerCore) == 0 {
			muted(c, t, m.SysManagerOverviewNoData())
			return
		}
		ui.Scroll(c).FillWidth().MaxHeight(coreListMaxHeight).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Padding(0, 4, 0, 0).Children(func() {
				for i := 0; i < len(data.CPUPerCore); i += 2 {
					c.Key(fmt.Sprintf("overview-core-row-%d", i))
					pair(c, func() { coreBar(c, t, i, data.CPUPerCore[i]) }, func() {
						if i+1 < len(data.CPUPerCore) {
							coreBar(c, t, i+1, data.CPUPerCore[i+1])
						}
					})
				}
			})
		})
	})
}

func coreBar(c *ui.Context, t *ui.Theme, index int, value float64) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		muted(c, t, fmt.Sprintf("C%d", index+1)).Width(28).Shrink(0).SingleLine()
		usageBar(c, t, value)
	})
}

func showDisks(c *ui.Context, data core.Overview, m locales.Messages, t *ui.Theme) {
	section(c, t, m.SysManagerOverviewDisks(), icons.HardDrive, uitheme.MonitorAttention, "", func() {
		disks := data.Disks
		if len(disks) == 0 {
			percent := domainmonitor.PercentOf(data.DiskUsedGB, data.DiskTotalGB)
			if domainmonitor.Valid(percent) {
				disks = []domainmonitor.Disk{{MountPoint: "/", UsedGB: data.DiskUsedGB, TotalGB: data.DiskTotalGB, Percent: percent}}
			}
		}
		if len(disks) == 0 {
			muted(c, t, m.SysManagerOverviewNoData())
		}
		for _, disk := range disks {
			detail := m.SysManagerOverviewUsedOf(storageText(disk.UsedGB), storageText(disk.TotalGB))
			usageRow(c, t, disk.MountPoint, detail, disk.Percent)
		}
	})
}

func showInterfaces(c *ui.Context, data core.Overview, m locales.Messages, t *ui.Theme) {
	section(c, t, m.SysManagerOverviewInterfaces(), icons.Network, networkColor, "", func() {
		if len(data.Interfaces) == 0 {
			muted(c, t, m.SysManagerOverviewNoData())
		}
		for _, iface := range data.Interfaces {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				detail := networkText(bytesText(float64(iface.RxBytes)), bytesText(float64(iface.TxBytes)))
				labelValue(c, t, iface.Name, detail)
				muted(c, t, networkText(rateText(iface.RxBytesPerSecond), rateText(iface.TxBytesPerSecond))).
					FillWidth().TextAlign(ui.End).SingleLine()
			})
		}
	})
}

func showProcesses(c *ui.Context, data core.Overview, m locales.Messages, t *ui.Theme) {
	section(c, t, m.SysManagerOverviewTopProcesses(), icons.Clock, t.Danger, "", func() {
		if len(data.TopProcesses) == 0 {
			muted(c, t, m.SysManagerOverviewNoData())
		}
		for _, process := range data.TopProcesses {
			usageRow(c, t, process.Command, fmt.Sprintf("PID %d", process.PID), process.MemPercent)
		}
	})
}

func showGPUs(c *ui.Context, data core.Overview, m locales.Messages, t *ui.Theme) {
	if len(data.GPUs) == 0 {
		return
	}
	section(c, t, m.MonitoringGpu(), icons.Monitor, uitheme.SeriesUpload, "", func() {
		ui.Scroll(c).FillWidth().MaxHeight(260).Children(func() {
			ui.Column(c).FillWidth().Gap(10).Padding(0, 4, 0, 0).Children(func() {
				for i, gpu := range data.GPUs {
					name := gpu.Name
					if name == "" {
						name = m.MonitoringGpu() + fmt.Sprintf(" %d", i+1)
					}
					var info []string
					if gpu.PCIAddress != "" {
						info = append(info, gpu.PCIAddress)
					}
					if domainmonitor.Valid(gpu.MemUsedMB) && domainmonitor.Valid(gpu.MemTotalMB) && gpu.MemTotalMB > 0 {
						info = append(info, m.SysManagerOverviewUsedOf(memoryText(gpu.MemUsedMB), memoryText(gpu.MemTotalMB)))
					}
					values := make([]float64, len(data.History))
					hasHistory := false
					for i, point := range data.History {
						values[i] = math.NaN()
						if usage, ok := point.GPUUsage[gpu.ID]; ok {
							values[i] = usage
							hasHistory = hasHistory || domainmonitor.Valid(usage)
						}
					}
					ui.Column(c).Key(gpu.ID).FillWidth().Gap(4).Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, name).Grow(1).MinWidth(0).SingleLine().Tooltip(name).
								FontSize(kit.M(c).Font.Footnote).FontWeight(500)
							hint := m.MonitoringGpuUtil()
							if !domainmonitor.Valid(gpu.Utilization) {
								hint = m.SysManagerOverviewNoData()
							}
							ui.Text(c, percent(gpu.Utilization, 0)).NoWrap().Shrink(0).
								FontSize(kit.M(c).Font.Callout).FontWeight(600).Tooltip(hint)
						})
						if len(info) > 0 {
							muted(c, t, strings.Join(info, " · "))
						}
						if hasHistory {
							drawTrend(c, values, 100, uitheme.SeriesUpload)
						}
					})
				}
			})
		})
	})
}

func diskIO(c *ui.Context, devices []domainmonitor.DiskIO, m locales.Messages, t *ui.Theme) {
	read, write := math.NaN(), math.NaN()
	if len(devices) > 0 {
		read, write = 0, 0
		for _, device := range devices {
			read += device.ReadBytesPerSecond
			write += device.WriteBytesPerSecond
		}
	}
	ui.Row(c).FillWidth().Wrap().Gap(8).Children(func() {
		muted(c, t, m.MonitoringDiskIO()).NoWrap()
		muted(c, t, m.MonitoringDiskRead()+" "+rateText(read)).NoWrap()
		muted(c, t, m.MonitoringDiskWrite()+" "+rateText(write)).NoWrap()
	})
}

func usageRow(c *ui.Context, t *ui.Theme, label, detail string, value float64) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		labelValue(c, t, label, detail)
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			usageBar(c, t, value)
		})
	})
}

func labelValue(c *ui.Context, t *ui.Theme, label, detail string) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(kit.M(c).Font.Caption).Grow(1).MinWidth(0).SingleLine().Tooltip(label)
		if detail != "" {
			muted(c, t, detail).NoWrap()
		}
	})
}

func usageBar(c *ui.Context, t *ui.Theme, value float64) {
	fill := t.Accent.Alpha(0.8)
	switch domainmonitor.ToneForPercent(value) {
	case domainmonitor.ToneWarning:
		fill = uitheme.MonitorAttention
	case domainmonitor.ToneDanger:
		fill = t.Danger
	}
	ui.Box(c).Grow(1).MinWidth(0).Height(4).Radius(2).Background(kit.Subtle(t)).Draw(func(p *ui.Painter, r ui.Rect) {
		if domainmonitor.Valid(value) && value > 0 {
			r.W *= float32(min(100, value) / 100)
			p.Fill(r, fill, 2)
		}
	})
	muted(c, t, percent(value, 1)).Width(38).Shrink(0).TextAlign(ui.End).NoWrap()
}

func muted(c *ui.Context, t *ui.Theme, text string) ui.Element {
	return ui.Text(c, text).FontSize(kit.M(c).Font.Caption2).TextColor(t.TextMuted)
}

func percent(value float64, digits int) string {
	if !domainmonitor.Valid(value) {
		return "—"
	}
	return fmt.Sprintf("%.*f%%", digits, value)
}

func networkText(rx, tx string) string { return "RX " + rx + " · TX " + tx }

func sumRates(rx, tx float64) float64 {
	if !domainmonitor.Valid(rx) {
		return tx
	}
	if !domainmonitor.Valid(tx) {
		return rx
	}
	return rx + tx
}

func rateText(value float64) string {
	if !domainmonitor.Valid(value) {
		return "—"
	}
	return bytesText(value) + "/s"
}

func bytesText(value float64) string {
	for i, unit := range []string{"B", "KB", "MB", "GB", "TB"} {
		if value < 1024 || unit == "TB" {
			if i == 0 {
				return fmt.Sprintf("%.0f %s", value, unit)
			}
			return fmt.Sprintf("%.1f %s", value, unit)
		}
		value /= 1024
	}
	return "—"
}

func memoryText(mb float64) string {
	if !domainmonitor.Valid(mb) {
		return "—"
	}
	if mb >= 1024 {
		return fmt.Sprintf("%.1f GB", mb/1024)
	}
	return fmt.Sprintf("%.0f MB", mb)
}

func storageText(gb float64) string {
	if !domainmonitor.Valid(gb) {
		return "—"
	}
	switch {
	case gb >= 1024:
		return fmt.Sprintf("%.1f TB", gb/1024)
	case gb >= 10:
		return fmt.Sprintf("%.0f GB", gb)
	default:
		return fmt.Sprintf("%.1f GB", gb)
	}
}

func loadText(load []float64) string {
	if len(load) == 0 {
		return "—"
	}
	fields := make([]string, len(load))
	for i, value := range load {
		fields[i] = fmt.Sprintf("%.2f", value)
	}
	return strings.Join(fields, " / ")
}

func uptimeText(seconds float64, m locales.Messages) string {
	if !domainmonitor.Valid(seconds) || seconds < 0 {
		return "—"
	}
	total := int(seconds)
	days, hours, minutes := total/86400, total%86400/3600, total%3600/60
	switch {
	case days > 0:
		return m.SysManagerDurationDays(days, hours)
	case hours > 0:
		return m.SysManagerDurationHours(hours, minutes)
	default:
		return m.SysManagerDurationMinutes(minutes)
	}
}
