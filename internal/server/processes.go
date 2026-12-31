package server

import (
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) allowProcessKill(r *http.Request, deviceID string) bool {
	s.ensureLimiters()
	u, _ := userFrom(r.Context())
	return s.processRate.allow("process:" + u.ID + ":" + deviceID)
}

func (s *Server) handleProcessesList(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "processes.list", nil, false, "open:processes")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleProcessKill(w http.ResponseWriter, r *http.Request) {
	pid, err := strconv.Atoi(r.PathValue("pid"))
	if err != nil || pid <= 1 {
		writeError(w, http.StatusBadRequest, "invalid process id")
		return
	}
	if !s.allowProcessKill(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "process action rate limit exceeded")
		return
	}
	var body struct {
		Signal string `json:"signal"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	signal := strings.TrimSpace(body.Signal)
	data, ok := s.manageCall(w, r, "processes.kill", map[string]any{
		"pid":    pid,
		"signal": signal,
	}, true, "process.kill")
	if !ok {
		return
	}
	writeManageData(w, data)
}
