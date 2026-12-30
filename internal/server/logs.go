package server

import (
	"net/http"
	"strconv"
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
