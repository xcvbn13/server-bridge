package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

// serveLogStream follows one log source and writes newline-delimited LogEntry
// JSON over the yamux stream until the client closes it.
func serveLogStream(stream net.Conn, br *bufio.Reader) {
	line, err := br.ReadBytes('\n')
	if err != nil {
		return
	}
	var req proto.LogStreamRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return
	}
	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		source = "system"
	}
	switch source {
	case "system", "app", "docker", "nginx":
	default:
		return
	}
	level := strings.ToUpper(strings.TrimSpace(req.Level))
	if level == "ALL" {
		level = ""
	}
	switch level {
	case "", "INFO", "WARN", "ERROR":
	default:
		return
	}
	var cursor *time.Time
	if strings.TrimSpace(req.Cursor) != "" {
		t, err := time.Parse(time.RFC3339Nano, req.Cursor)
		if err != nil {
			return
		}
		cursor = &t
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, br)
		cancel()
	}()

	entries := make(chan proto.LogEntry, 128)
	go func() {
		defer close(entries)
		switch source {
		case "system":
			followJournal(ctx, false, entries)
		case "app":
			followJournal(ctx, true, entries)
		case "docker":
			followDocker(ctx, entries)
		case "nginx":
			followNginx(ctx, entries)
		}
	}()

	for entry := range entries {
		if cursor != nil {
			ts, err := time.Parse(time.RFC3339Nano, entry.Timestamp)
			if err != nil || !ts.After(*cursor) {
				continue
			}
		}
		filtered := filterLogEntries([]proto.LogEntry{entry}, level, req.Q, nil, nil)
		if len(filtered) == 0 {
			continue
		}
		raw, err := json.Marshal(filtered[0])
		if err != nil {
			continue
		}
		if _, err := stream.Write(append(raw, '\n')); err != nil {
			cancel()
			return
		}
	}
}

func sendLogEntry(ctx context.Context, out chan<- proto.LogEntry, entry proto.LogEntry) bool {
	select {
	case out <- entry:
		return true
	case <-ctx.Done():
		return false
	}
}

func followJournal(ctx context.Context, app bool, out chan<- proto.LogEntry) {
	args := []string{"-f", "-n", "20", "-o", "json", "--no-pager"}
	if app {
		args = append(args, "-u", "server-bridge-agent", "-u", "server-bridge")
	}
	source := "system"
	if app {
		source = "app"
	}
	cmd := exec.CommandContext(ctx, "journalctl", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		return
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		entries := parseJournalJSON(sc.Bytes(), "", source)
		for _, entry := range entries {
			if !sendLogEntry(ctx, out, entry) {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return
			}
		}
	}
	_ = cmd.Wait()
}

func followDocker(ctx context.Context, out chan<- proto.LogEntry) {
	list, err := dockerContainers(ctx, true)
	if err != nil {
		return
	}
	targets := list.Containers
	// shortcut: live Docker aggregation follows up to 20 containers; move to daemon events when larger hosts are common.
	if len(targets) > 20 {
		targets = targets[:20]
	}
	var wg sync.WaitGroup
	for _, c := range targets {
		name := c.ID
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		wg.Add(1)
		go func(id, name string) {
			defer wg.Done()
			followDockerContainer(ctx, id, name, out)
		}(c.ID, name)
	}
	wg.Wait()
}

func followDockerContainer(ctx context.Context, ref, name string, out chan<- proto.LogEntry) {
	d := newDockerAPI()
	tty := false
	if body, _, err := d.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(ref)+"/json", nil); err == nil {
		var raw struct {
			Config struct {
				Tty bool `json:"Tty"`
			} `json:"Config"`
		}
		if json.Unmarshal(body, &raw) == nil {
			tty = raw.Config.Tty
		}
	}
	q := url.Values{
		"follow": {"1"}, "stdout": {"1"}, "stderr": {"1"},
		"timestamps": {"1"}, "tail": {"20"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.base+"/containers/"+url.PathEscape(ref)+"/logs?"+q.Encode(), nil)
	if err != nil {
		return
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return
	}
	emit := func(line string) bool {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return true
		}
		entry := proto.LogEntry{Source: "docker", Container: name, Level: "INFO"}
		if ts, rest, ok := splitDockerLogTimestamp(line); ok {
			entry.Timestamp = ts
			line = rest
		}
		entry.Message = line
		entry.Level = guessLogLevel(line)
		return sendLogEntry(ctx, out, entry)
	}
	if tty {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			if !emit(sc.Text()) {
				return
			}
		}
		return
	}
	br := bufio.NewReader(resp.Body)
	for {
		var hdr [8]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		if hdr[0] > 2 || hdr[1] != 0 || hdr[2] != 0 || hdr[3] != 0 {
			return
		}
		size := binary.BigEndian.Uint32(hdr[4:8])
		if size > 1024*1024 {
			return
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(br, payload); err != nil {
			return
		}
		for _, line := range strings.Split(strings.TrimRight(string(payload), "\n"), "\n") {
			if !emit(line) {
				return
			}
		}
	}
}

func followNginx(ctx context.Context, out chan<- proto.LogEntry) {
	files, err := os.ReadDir(nginxLogRoot)
	if err != nil {
		return
	}
	var paths []string
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".log") {
			continue
		}
		path, err := safeNginxPath(nginxLogRoot, f.Name())
		if err != nil {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		paths = append(paths, path)
		if len(paths) >= 20 {
			break
		}
	}
	if len(paths) == 0 {
		return
	}
	args := append([]string{"-n", "20", "-F", "--"}, paths...)
	cmd := exec.CommandContext(ctx, "tail", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		return
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "==>") {
			continue
		}
		if entry, ok := parseNginxLine(line); ok {
			if !sendLogEntry(ctx, out, entry) {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return
			}
		}
	}
	_ = cmd.Wait()
}
