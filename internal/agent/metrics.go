package agent

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

// Metrics are sampled only when the dashboard asks for them, so an idle device
// costs nothing. The CPU delta is kept between requests, which makes each sample
// an average over the dashboard poll interval (no background sampler goroutine).
var cpuMu sync.Mutex
var cpuPrevTotal, cpuPrevIdle float64

func collectMetrics() proto.Metrics {
	du, dt := diskStats()
	swapTotal, swapFree := memInfo("SwapTotal"), memInfo("SwapFree")
	var swapUsed uint64
	if swapFree < swapTotal {
		swapUsed = swapTotal - swapFree
	}
	return proto.Metrics{
		CPUPercent: cpuPercent(),
		MemUsed:    memUsed(),
		MemTotal:   memTotal(),
		SwapUsed:   swapUsed,
		SwapTotal:  swapTotal,
		TempC:      tempC(),
		DiskUsed:   du,
		DiskTotal:  dt,
		UptimeSec:  uptimeSec(),
	}
}

func cpuPercent() float64 {
	total, idle := readCPUTimes()
	cpuMu.Lock()
	defer cpuMu.Unlock()
	if cpuPrevTotal == 0 || total <= cpuPrevTotal {
		// First sample: take a short baseline instead of blocking a full poll.
		cpuPrevTotal, cpuPrevIdle = total, idle
		time.Sleep(100 * time.Millisecond)
		total, idle = readCPUTimes()
	}
	dTotal := total - cpuPrevTotal
	dIdle := idle - cpuPrevIdle
	cpuPrevTotal, cpuPrevIdle = total, idle
	if dTotal <= 0 {
		return 0
	}
	p := 100 * (1 - dIdle/dTotal)
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func readCPUTimes() (total, idle float64) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	return parseCPUTimes(string(b))
}

func parseCPUTimes(stat string) (total, idle float64) {
	line := strings.SplitN(stat, "\n", 2)[0]
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return 0, 0
	}
	for i := 1; i < len(f); i++ {
		v, _ := strconv.ParseFloat(f[i], 64)
		total += v
		if i == 4 || i == 5 { // idle + iowait
			idle += v
		}
	}
	return total, idle
}

func memInfo(key string) uint64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, key+":") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				v, _ := strconv.ParseUint(f[1], 10, 64)
				return v * 1024 // kB -> bytes
			}
		}
	}
	return 0
}

func memTotal() uint64 { return memInfo("MemTotal") }

func memUsed() uint64 {
	total, avail := memInfo("MemTotal"), memInfo("MemAvailable")
	if avail >= total {
		return 0
	}
	return total - avail
}

func tempC() float64 {
	b, err := os.ReadFile("/sys/class/thermal/thermal_zone0/temp")
	if err != nil {
		return 0
	}
	milli, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil {
		return 0
	}
	return milli / 1000
}

func diskStats() (used, total uint64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err != nil {
		return 0, 0
	}
	total = st.Blocks * uint64(st.Bsize)
	free := st.Bfree * uint64(st.Bsize)
	if free >= total {
		return 0, total
	}
	return total - free, total
}

func uptimeSec() int64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	sec, _ := strconv.ParseFloat(f[0], 64)
	return int64(sec)
}
