package server

import (
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) handleDockerComposeList(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.compose.list", nil, false, "open:docker")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerComposeGet(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.compose.get", map[string]string{"project": r.PathValue("project")}, false, "docker.inspect")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerComposeAction(w http.ResponseWriter, r *http.Request) {
	if !s.allowDockerAction(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "docker action rate limit exceeded")
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	action := strings.TrimSpace(body.Action)
	data, ok := s.manageCall(w, r, "docker.compose.action", map[string]string{
		"project": r.PathValue("project"),
		"action":  action,
	}, true, "docker.compose.action")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerComposeLogs(w http.ResponseWriter, r *http.Request) {
	lines, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	data, ok := s.manageCall(w, r, "docker.compose.logs", map[string]any{
		"project": r.PathValue("project"),
		"service": r.URL.Query().Get("service"),
		"lines":   lines,
	}, false, "docker.compose.logs")
	if !ok {
		return
	}
	writeManageData(w, data)
}
