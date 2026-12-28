package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (m *hostMonitor) cpuSample(stat string) *float64 {
	fields := strings.Fields(strings.SplitN(stat, "\n", 2)[0])
	if len(fields) < 5 || fields[0] != "cpu" {
		return nil
	}
	var total, idle uint64
	// guest 和 guest_nice 已包含在 user 和 nice 内。
	for i, field := range fields[1:min(9, len(fields))] {
		v, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return nil
		}
		total += v
		if i == 3 || i == 4 {
			idle += v
		}
	}
	return m.usage(total, idle)
}

func readText(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

func parseBoardStatus(raw string) *uint32 {
	val, ok := strings.CutPrefix(strings.TrimSpace(raw), "throttled=0x")
	if !ok {
		return nil
	}
	n, err := strconv.ParseUint(val, 16, 32)
	if err != nil {
		return nil
	}
	flags := uint32(n)
	return &flags
}

func (m *hostMonitor) read(ctx context.Context) hostStats {
	stats := hostStats{CPU: m.cpuSample(readText("/proc/stat"))}
	for _, line := range strings.Split(readText("/proc/meminfo"), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[2] != "kB" {
			continue
		}
		n, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			stats.Memory = n * 1024
		case "MemAvailable:":
			stats.Available = n * 1024
		}
	}
	if f := strings.Fields(readText("/proc/loadavg")); len(f) > 0 {
		if load, err := strconv.ParseFloat(f[0], 64); err == nil && load >= 0 {
			stats.Load = &load
		}
	}
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*")
	for _, zone := range zones {
		typ := strings.ToLower(readText(zone + "/type"))
		if !strings.Contains(typ, "cpu") && typ != "x86_pkg_temp" && typ != "soc-thermal" {
			continue
		}
		if v, err := strconv.Atoi(readText(zone + "/temp")); err == nil && v >= -40000 && v <= 160000 {
			temp := float64(v) / 1000
			stats.Temperature = &temp
			break
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	if b, err := exec.CommandContext(ctx, "vcgencmd", "get_throttled").Output(); err == nil {
		stats.Throttled = parseBoardStatus(string(b))
	}
	return stats
}
