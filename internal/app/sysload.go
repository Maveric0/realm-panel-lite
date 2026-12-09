package app

import (
	"bufio"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// sysLoad: how busy a server is, for the monitor page. CPU is the share of
// all cores busy since the last reading; memory "used" is total minus what
// the kernel says is available (page cache counts as available).
type sysLoad struct {
	CPUPct   float64 `json:"cpu_pct"`
	Cores    int     `json:"cores"`
	MemUsed  uint64  `json:"mem_used"`       // bytes
	MemTotal uint64  `json:"mem_total"`      // bytes
	Boot     int64   `json:"boot,omitempty"` // when the server booted, unix seconds; 0 if unknown
	// StealPct: share of the time the hypervisor kept the CPU from us since
	// the last reading (part of CPUPct). It stays high when the host withholds
	// CPU time: an oversold host, or one that caps this server's CPU. nil on
	// the agent's first reading (nothing to compare with yet).
	StealPct *float64 `json:"steal_pct,omitempty"`
}

// cpuMeter turns the /proc/stat counters into a busy share between two
// readings. Each caller keeps its own meter.
type cpuMeter struct {
	idle, steal, total uint64
}

// read: the load now; nil where /proc is missing (not Linux).
func (m *cpuMeter) read() *sysLoad {
	idle, steal, total, ok := procCPU()
	used, all, mok := procMem()
	if !ok && !mok {
		return nil
	}
	l := &sysLoad{Cores: runtime.NumCPU(), MemUsed: used, MemTotal: all, Boot: procBoot()}
	if ok {
		if m.total > 0 && total > m.total {
			busy := float64((total - m.total) - (idle - min(idle, m.idle)))
			l.CPUPct = clampPct(busy * 100 / float64(total-m.total))
			st := clampPct(float64(steal-min(steal, m.steal)) * 100 / float64(total-m.total))
			l.StealPct = &st
		}
		m.idle, m.steal, m.total = idle, steal, total
	}
	return l
}

func clampPct(v float64) float64 {
	if v < 0 || v != v {
		return 0
	}
	if v > 100 {
		return 100
	}
	return float64(int(v*10+0.5)) / 10
}

func procCPU() (idle, steal, total uint64, ok bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, 0, false
	}
	defer f.Close()
	return parseProcStat(f)
}

// parseProcStat reads the "cpu" line: user nice system idle iowait irq
// softirq steal (guest time is already in user). Idle includes iowait.
func parseProcStat(r io.Reader) (idle, steal, total uint64, ok bool) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 5 || fs[0] != "cpu" {
			continue
		}
		for i, s := range fs[1:] {
			if i >= 8 {
				break
			}
			v, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				return 0, 0, 0, false
			}
			total += v
			if i == 3 || i == 4 {
				idle += v
			}
			if i == 7 {
				steal = v
			}
		}
		return idle, steal, total, true
	}
	return 0, 0, 0, false
}

// procBoot: when the server booted (the "btime" line of /proc/stat), unix
// seconds; 0 if unknown.
func procBoot() int64 {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0
	}
	defer f.Close()
	return parseBootTime(f)
}

func parseBootTime(r io.Reader) int64 {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "btime "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err == nil && n > 0 {
				return n
			}
			return 0
		}
	}
	return 0
}

func procMem() (used, total uint64, ok bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	return parseMemInfo(f)
}

func parseMemInfo(r io.Reader) (used, total uint64, ok bool) {
	var avail uint64
	var haveTotal, haveAvail bool
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fs[1], 10, 64)
		if err != nil {
			continue
		}
		switch fs[0] {
		case "MemTotal:":
			total, haveTotal = v*1024, true
		case "MemAvailable:":
			avail, haveAvail = v*1024, true
		}
	}
	if !haveTotal || !haveAvail || avail > total {
		return 0, 0, false
	}
	return total - avail, total, true
}
