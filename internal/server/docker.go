package server

import (
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) handleDockerOverview(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.overview", nil, false, "open:docker")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerContainers(w http.ResponseWriter, r *http.Request) {
	all := r.URL.Query().Get("all") != "0"
	data, ok := s.manageCall(w, r, "docker.containers", map[string]bool{"all": all}, false, "")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerInspect(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.inspect", map[string]string{"container": r.PathValue("cid")}, false, "docker.inspect")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerLogs(w http.ResponseWriter, r *http.Request) {
	lines, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	data, ok := s.manageCall(w, r, "docker.logs", map[string]any{
		"container": r.PathValue("cid"),
		"lines":     lines,
	}, false, "docker.logs")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerStats(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.stats", map[string]string{"container": r.PathValue("cid")}, false, "")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerAction(w http.ResponseWriter, r *http.Request) {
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
	data, ok := s.manageCall(w, r, "docker.container.action", map[string]string{
		"container": r.PathValue("cid"),
		"action":    action,
	}, true, "docker.container.action")
	if !ok {
		return
	}
	writeManageData(w, data)
}
