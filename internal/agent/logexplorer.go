package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

type logQueryArgs struct {
	Source string `json:"source"`
	Level  string `json:"level"`
	Q      string `json:"q"`
	Since  string `json:"since"`
	Until  string `json:"until"`
	Limit  int    `json:"limit"`
	Cursor string `json:"cursor"`
}

const (
	defaultLogLimit = 200
	maxLogLimit     = 1000
	nginxLogRoot    = "/var/log/nginx"
	maxNginxBytes   = 2 << 20
)

func logExplorerQuery(ctx context.Context, args logQueryArgs) (proto.LogQueryResult, error) {
	source := strings.ToLower(strings.TrimSpace(args.Source))
	if source == "" {
		source = "system"
	}
	switch source {
	case "system", "app", "docker", "nginx":
	default:
		return proto.LogQueryResult{}, errors.New("unsupported log source")
	}
	level := strings.ToUpper(strings.TrimSpace(args.Level))
	if level == "" || level == "ALL" {
		level = ""
	} else {
		switch level {
		case "INFO", "WARN", "ERROR":
		default:
			return proto.LogQueryResult{}, errors.New("invalid log level")
		}
	}
	limit := args.Limit
	if limit <= 0 {
		limit = defaultLogLimit
	}
	if limit > maxLogLimit {
		limit = maxLogLimit
	}
	offset, err := parseLogCursor(args.Cursor)
	if err != nil {
		return proto.LogQueryResult{}, err
	}
	var since, until *time.Time
	if strings.TrimSpace(args.Since) != "" {
		t, err := time.Parse(time.RFC3339, args.Since)
		if err != nil {
			return proto.LogQueryResult{}, errors.New("invalid since")
		}
		since = &t
	}
	if strings.TrimSpace(args.Until) != "" {
		t, err := time.Parse(time.RFC3339, args.Until)
		if err != nil {
			return proto.LogQueryResult{}, errors.New("invalid until")
		}
		until = &t
	}

	var entries []proto.LogEntry
	switch source {
	case "system":
		entries, err = queryJournal(ctx, false, args, since, until)
	case "app":
		entries, err = queryJournal(ctx, true, args, since, until)
	case "docker":
		entries, err = queryDockerLogs(ctx)
	case "nginx":
		entries, err = readNginxLogs(nginxLogRoot)
	}
	if err != nil {
		return proto.LogQueryResult{}, err
	}
	entries = filterLogEntries(entries, level, args.Q, since, until)
	page, next, err := paginateLogs(entries, offset, limit)
	if err != nil {
		return proto.LogQueryResult{}, err
	}
	return proto.LogQueryResult{Entries: page, NextCursor: next}, nil
}

func parseLogCursor(cursor string) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(cursor)
	if err != nil || n < 0 {
		return 0, errors.New("invalid cursor")
	}
	return n, nil
}

func paginateLogs(entries []proto.LogEntry, offset, limit int) ([]proto.LogEntry, string, error) {
	if limit <= 0 || limit > maxLogLimit {
		return nil, "", errors.New("invalid limit")
	}
	if offset >= len(entries) {
		return []proto.LogEntry{}, "", nil
	}
	end := offset + limit
	if end > len(entries) {
		end = len(entries)
	}
	page := entries[offset:end]
	next := ""
	if end < len(entries) {
		next = strconv.Itoa(end)
	}
	return page, next, nil
}

func queryJournal(ctx context.Context, app bool, args logQueryArgs, since, until *time.Time) ([]proto.LogEntry, error) {
	cmdArgs := []string{"--no-pager", "-o", "json", "-n", strconv.Itoa(2000)}
	if app {
		cmdArgs = append(cmdArgs, "-u", "server-bridge-agent", "-u", "server-bridge")
	}
	if since != nil {
		cmdArgs = append(cmdArgs, "--since="+since.Format(time.RFC3339))
	}
	if until != nil {
		cmdArgs = append(cmdArgs, "--until="+until.Format(time.RFC3339))
	}
	out, _, err := runCmd(ctx, "journalctl", cmdArgs...)
	if err != nil {
		return nil, err
	}
	source := "system"
	if app {
		source = "app"
	}
	return parseJournalJSON([]byte(out), "", source), nil
}

func queryDockerLogs(ctx context.Context) ([]proto.LogEntry, error) {
	list, err := dockerContainers(ctx, true)
	if err != nil {
		return nil, err
	}
	// shortcut: docker source aggregates up to 20 containers, switch to daemon log streaming when hosts commonly exceed that.
	const maxContainers = 20
	var all []proto.LogEntry
	for i, c := range list.Containers {
		if i >= maxContainers {
			break
		}
		res, err := dockerLogs(ctx, c.ID, 200)
		if err != nil {
			continue
		}
		name := c.ID
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		for _, entry := range res.Entries {
			entry.Source = "docker"
			entry.Container = name
			all = append(all, entry)
		}
	}
	sortLogEntriesNewestFirst(all)
	return all, nil
}

func filterLogEntries(entries []proto.LogEntry, level, q string, since, until *time.Time) []proto.LogEntry {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]proto.LogEntry, 0, len(entries))
	for _, e := range entries {
		if level != "" && normalizeLogLevel(e.Level) != level {
			continue
		}
		if q != "" {
			hay := strings.ToLower(e.Message + " " + e.Source + " " + e.Unit + " " + e.Container)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		if since != nil || until != nil {
			ts, err := time.Parse(time.RFC3339Nano, e.Timestamp)
			if err != nil {
				continue
			}
			if since != nil && ts.Before(*since) {
				continue
			}
			if until != nil && ts.After(*until) {
				continue
			}
		}
		out = append(out, e)
	}
	sortLogEntriesNewestFirst(out)
	return out
}

func safeNginxPath(root, name string) (string, error) {
	if name == "" || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return "", errors.New("invalid nginx log path")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(absRoot, name)
	if full != absRoot && !strings.HasPrefix(full, absRoot+string(os.PathSeparator)) {
		return "", errors.New("invalid nginx log path")
	}
	return full, nil
}

func readNginxLogs(root string) ([]proto.LogEntry, error) {
	files, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []proto.LogEntry{}, nil
		}
		return nil, err
	}
	var out []proto.LogEntry
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".log") {
			continue
		}
		path, err := safeNginxPath(root, f.Name())
		if err != nil {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		data, err := readFileTail(path, maxNginxBytes)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			if entry, ok := parseNginxLine(line); ok {
				out = append(out, entry)
			}
		}
	}
	sortLogEntriesNewestFirst(out)
	return out, nil
}

func readFileTail(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	offset := int64(0)
	if info.Size() > maxBytes {
		offset = info.Size() - maxBytes
	}
	buf := make([]byte, info.Size()-offset)
	n, err := f.ReadAt(buf, offset)
	if err != nil && n == 0 {
		return nil, err
	}
	return buf[:n], nil
}

func parseNginxLine(line string) (proto.LogEntry, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return proto.LogEntry{}, false
	}
	entry := proto.LogEntry{Source: "nginx", Level: "INFO", Message: line}
	start := strings.IndexByte(line, '[')
	end := strings.IndexByte(line, ']')
	if start >= 0 && end > start+1 {
		raw := line[start+1 : end]
		if t, err := time.Parse("02/Jan/2006:15:04:05 -0700", raw); err == nil {
			entry.Timestamp = t.Format(time.RFC3339Nano)
		}
	}
	if entry.Timestamp == "" {
		if i := strings.IndexByte(line, ' '); i > 0 {
			if t, err := time.Parse(time.RFC3339Nano, line[:i]); err == nil {
				entry.Timestamp = t.Format(time.RFC3339Nano)
			}
		}
	}
	// Nginx combined logs contain the HTTP status as the 9th quoted field.
	if i := strings.Index(line, `"`); i >= 0 {
		rest := line[i+1:]
		if j := strings.Index(rest, `"`); j >= 0 {
			fields := strings.Fields(rest[j+1:])
			if len(fields) > 0 {
				if status, err := strconv.Atoi(fields[0]); err == nil {
					switch {
					case status >= 500:
						entry.Level = "ERROR"
					case status >= 400:
						entry.Level = "WARN"
					}
				}
			}
		}
	}
	return entry, true
}
