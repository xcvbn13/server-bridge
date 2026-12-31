package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

// parseJournalJSON converts journalctl -o json output into normalized entries.
func parseJournalJSON(data []byte, defaultUnit, source string) []proto.LogEntry {
	entries := make([]proto.LogEntry, 0)
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(line, &raw); err != nil {
			continue
		}
		entry := proto.LogEntry{
			Source: source,
			Level:  "INFO",
			Unit:   defaultUnit,
		}
		if u := journalString(raw["_SYSTEMD_UNIT"]); u != "" {
			entry.Unit = u
		}
		if s := journalString(raw["SYSLOG_IDENTIFIER"]); s != "" && entry.Unit == "" {
			entry.Unit = s
		}
		if ts := journalTimestamp(raw["__REALTIME_TIMESTAMP"]); ts != "" {
			entry.Timestamp = ts
		}
		if p := journalString(raw["PRIORITY"]); p != "" {
			if n, err := strconv.Atoi(p); err == nil {
				entry.Level = journalPriorityLevel(n)
			}
		}
		entry.Message = journalString(raw["MESSAGE"])
		if entry.Message != "" || entry.Timestamp != "" {
			entries = append(entries, entry)
		}
	}
	sortLogEntriesNewestFirst(entries)
	return entries
}

func journalString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b []int
	if json.Unmarshal(raw, &b) == nil {
		buf := make([]byte, len(b))
		for i, v := range b {
			if v < 0 || v > 255 {
				return ""
			}
			buf[i] = byte(v)
		}
		return string(buf)
	}
	return ""
}

func journalTimestamp(raw json.RawMessage) string {
	us := journalString(raw)
	if us == "" {
		return ""
	}
	n, err := strconv.ParseInt(us, 10, 64)
	if err != nil {
		return ""
	}
	return time.Unix(0, n*1000).UTC().Format(time.RFC3339Nano)
}

func journalPriorityLevel(priority int) string {
	switch {
	case priority <= 3:
		return "ERROR"
	case priority == 4:
		return "WARN"
	default:
		return "INFO"
	}
}

func normalizeLogLevel(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "ERROR", "ERR", "FATAL", "CRITICAL":
		return "ERROR"
	case "WARN", "WARNING":
		return "WARN"
	default:
		return "INFO"
	}
}

func sortLogEntriesNewestFirst(entries []proto.LogEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Timestamp > entries[j].Timestamp
	})
}
