package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

func (s *Server) handleLogsQuery(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	args := map[string]any{
		"source": q.Get("source"),
		"level":  q.Get("level"),
		"q":      q.Get("q"),
		"since":  q.Get("since"),
		"until":  q.Get("until"),
		"limit":  limit,
		"cursor": q.Get("cursor"),
	}
	data, ok := s.manageCall(w, r, "logs.query", args, false, "open:logs")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func validLogStreamSource(source string) bool {
	switch source {
	case "", "system", "app", "docker", "nginx":
		return true
	}
	return false
}

func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.ManagementModules {
		writeError(w, http.StatusServiceUnavailable, "management modules disabled")
		return
	}
	q := r.URL.Query()
	source := q.Get("source")
	if !validLogStreamSource(source) {
		writeError(w, http.StatusBadRequest, "unsupported log source")
		return
	}
	level := q.Get("level")
	switch level {
	case "", "all", "ALL", "info", "INFO", "warn", "WARN", "error", "ERROR":
	default:
		writeError(w, http.StatusBadRequest, "invalid log level")
		return
	}
	u, device, sess, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	c, err := websocket.Accept(w, r, websocketOptions)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(4096)

	stream, err := openStream(sess, "logs")
	if err != nil {
		_ = c.Close(websocket.StatusInternalError, "device error")
		return
	}
	defer stream.Close()
	req := proto.LogStreamRequest{
		Source: source,
		Level:  level,
		Q:      q.Get("q"),
		Cursor: q.Get("cursor"),
	}
	line, _ := json.Marshal(req)
	if _, err := stream.Write(append(line, '\n')); err != nil {
		_ = c.Close(websocket.StatusInternalError, "device error")
		return
	}
	s.store.Audit(r.Context(), u.ID, device.ID, "open:logs-stream")

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Browser only needs to signal disconnect; ignore any data it sends.
	go func() {
		for {
			if _, _, err := c.Read(ctx); err != nil {
				cancel()
				_ = stream.Close()
				return
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pingCtx, pingCancel := context.WithTimeout(ctx, 10*time.Second)
				err := c.Ping(pingCtx)
				pingCancel()
				if err != nil {
					cancel()
					_ = stream.Close()
					return
				}
			}
		}
	}()

	br := bufio.NewReader(stream)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if err := c.Write(ctx, websocket.MessageText, line); err != nil {
			return
		}
	}
}
