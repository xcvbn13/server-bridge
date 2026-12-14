package server

import (
	"embed"
	"net/http"
	"regexp"
)

// Binaries are placed in this directory at Docker build time (see
// deploy/server.Dockerfile) so the dashboard is fully self-hosted:
// `curl https://DOMAIN/install.sh` downloads the agent from the same server.
//
//go:embed all:downloads
var downloadsFS embed.FS

var downloadNameRe = regexp.MustCompile(`^(server-bridge-linux-[a-z0-9]+|SHA256SUMS)$`)

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !downloadNameRe.MatchString(name) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	b, err := downloadsFS.ReadFile("downloads/" + name)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write(b)
}
