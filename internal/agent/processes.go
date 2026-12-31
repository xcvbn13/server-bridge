package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

const (
	procRoot          = "/proc"
	processSampleWait = 100 * time.Millisecond
	maxProcessCommand = 1024
)

type processSample struct {
	info  proto.ProcessInfo
	ticks uint64
	start uint64
}

type processTicks struct {
	ticks uint64
	start uint64
}

// CPU percentages are averages over the interval between two process list
// requests, matching the dashboard's on-demand sampling model.
var (
	processMu     sync.Mutex
	processPrev   map[int]processTicks
	processPrevAt time.Time
)

func listProcesses(ctx context.Context) (proto.ProcessList, error) {
	processMu.Lock()
	defer processMu.Unlock()

	samples, sampledAt, err := readProcessSamples()
	if err != nil {
		return proto.ProcessList{}, err
	}
	if processPrevAt.IsZero() {
		firstAt := sampledAt
		timer := time.NewTimer(processSampleWait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return proto.ProcessList{}, errors.New("command timed out")
		case <-timer.C:
		}
		next, nextAt, nextErr := readProcessSamples()
		if nextErr != nil {
			return proto.ProcessList{}, nextErr
		}
		processPrev = ticksOf(samples)
		processPrevAt = firstAt
		samples, sampledAt = next, nextAt
	}

	elapsed := sampledAt.Sub(processPrevAt).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	processes := make([]proto.ProcessInfo, 0, len(samples))
	for _, sample := range samples {
		info := sample.info
		if elapsed > 0 {
			if prev, ok := processPrev[info.PID]; ok && prev.start == sample.start && sample.ticks >= prev.ticks {
				info.CPUPercent = math.Round(float64(sample.ticks-prev.ticks)/elapsed*10) / 10
			}
		}
		processes = append(processes, info)
	}
	processPrev = ticksOf(samples)
	processPrevAt = sampledAt
	return proto.ProcessList{Processes: processes}, nil
}

func ticksOf(samples []processSample) map[int]processTicks {
	ticks := make(map[int]processTicks, len(samples))
	for _, sample := range samples {
		ticks[sample.info.PID] = processTicks{ticks: sample.ticks, start: sample.start}
	}
	return ticks
}

func readProcessSamples() ([]processSample, time.Time, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, time.Time{}, err
	}
	users := make(map[uint32]string)
	samples := make([]processSample, 0, len(entries))
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		sample, ok := readProcessSample(pid, users)
		if ok {
			samples = append(samples, sample)
		}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].info.PID < samples[j].info.PID })
	return samples, time.Now(), nil
}

func readProcessSample(pid int, users map[uint32]string) (processSample, bool) {
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	statRaw, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return processSample{}, false
	}
	stat, err := parseProcStat(string(statRaw))
	if err != nil {
		return processSample{}, false
	}

	uid, userOK := uint32(0), false
	if raw, err := os.ReadFile(filepath.Join(dir, "status")); err == nil {
		uid, userOK = parseProcessUID(string(raw))
	}
	username := "unknown"
	if userOK {
		username = lookupProcessUser(uid, users)
	}
	commandRaw, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
	command := parseProcessCommand(commandRaw, stat.Comm)
	memory := uint64(0)
	if stat.RSS > 0 {
		memory = uint64(stat.RSS) * uint64(os.Getpagesize())
	}
	info := proto.ProcessInfo{
		PID:         pid,
		PPID:        stat.PPID,
		Name:        stat.Comm,
		User:        username,
		UID:         uid,
		Command:     command,
		State:       stat.State,
		MemoryBytes: memory,
		Threads:     stat.Threads,
	}
	return processSample{info: info, ticks: stat.Ticks, start: stat.Start}, true
}

type procStat struct {
	Comm    string
	State   string
	PPID    int
	Ticks   uint64
	Start   uint64
	Threads int
	RSS     int64
}

func parseProcStat(line string) (procStat, error) {
	left := strings.IndexByte(line, '(')
	right := strings.LastIndexByte(line, ')')
	if left < 0 || right <= left || right >= len(line) {
		return procStat{}, errors.New("invalid proc stat")
	}
	fields := strings.Fields(line[right+1:])
	if len(fields) < 22 {
		return procStat{}, errors.New("invalid proc stat")
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return procStat{}, err
	}
	utime, err := strconv.ParseUint(fields[11], 10, 64)
	if err != nil {
		return procStat{}, err
	}
	stime, err := strconv.ParseUint(fields[12], 10, 64)
	if err != nil {
		return procStat{}, err
	}
	threads, err := strconv.Atoi(fields[17])
	if err != nil {
		return procStat{}, err
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return procStat{}, err
	}
	rss, err := strconv.ParseInt(fields[21], 10, 64)
	if err != nil {
		return procStat{}, err
	}
	return procStat{
		Comm:    line[left+1 : right],
		State:   fields[0],
		PPID:    ppid,
		Ticks:   utime + stime,
		Start:   start,
		Threads: threads,
		RSS:     rss,
	}, nil
}

func parseProcessUID(status string) (uint32, bool) {
	for _, line := range strings.Split(status, "\n") {
		if strings.HasPrefix(line, "Uid:") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				return 0, false
			}
			uid, err := strconv.ParseUint(fields[1], 10, 32)
			if err != nil {
				return 0, false
			}
			return uint32(uid), true
		}
	}
	return 0, false
}

func lookupProcessUser(uid uint32, cache map[uint32]string) string {
	if name, ok := cache[uid]; ok {
		return name
	}
	id := strconv.FormatUint(uint64(uid), 10)
	name := id
	if u, err := user.LookupId(id); err == nil && u.Username != "" {
		name = u.Username
	}
	cache[uid] = name
	return name
}

func parseProcessCommand(raw []byte, comm string) string {
	parts := bytes.Split(raw, []byte{0})
	args := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		args = append(args, string(part))
	}
	if len(args) == 0 {
		return "[" + comm + "]"
	}
	command := strings.Join(args, " ")
	if !utf8.ValidString(command) {
		command = strings.ToValidUTF8(command, "\uFFFD")
	}
	if len(command) > maxProcessCommand {
		cut := maxProcessCommand
		for cut > 0 && !utf8.RuneStart(command[cut]) {
			cut--
		}
		command = command[:cut] + "…"
	}
	return command
}

func parseProcessSignal(signal string) (syscall.Signal, string, bool) {
	switch strings.ToUpper(strings.TrimSpace(signal)) {
	case "", "TERM", "SIGTERM":
		return syscall.SIGTERM, "SIGTERM", true
	case "KILL", "SIGKILL":
		return syscall.SIGKILL, "SIGKILL", true
	default:
		return 0, "", false
	}
}

func killProcess(ctx context.Context, pid int, signal string) (proto.ProcessActionResult, error) {
	if pid <= 1 || pid == os.Getpid() {
		return proto.ProcessActionResult{}, errors.New("invalid process id")
	}
	sig, name, ok := parseProcessSignal(signal)
	if !ok {
		return proto.ProcessActionResult{}, errors.New("unsupported process signal")
	}
	select {
	case <-ctx.Done():
		return proto.ProcessActionResult{}, errors.New("command timed out")
	default:
	}
	if err := syscall.Kill(pid, sig); err != nil {
		switch {
		case errors.Is(err, syscall.ESRCH):
			return proto.ProcessActionResult{}, errors.New("process not found")
		case errors.Is(err, syscall.EPERM):
			return proto.ProcessActionResult{}, errors.New("permission denied")
		default:
			return proto.ProcessActionResult{}, err
		}
	}
	return proto.ProcessActionResult{
		OK:      true,
		Message: fmt.Sprintf("sent %s to process %d", name, pid),
	}, nil
}
