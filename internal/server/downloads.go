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

// Installer modules are served separately because piped shell execution has no
// filesystem directory from which install.sh can source them.
//
//go:embed all:installer
var installerFS embed.FS

var downloadNameRe = regexp.MustCompile(`^(server-bridge-linux-[a-z0-9]+|SHA256SUMS)$`)
var installerNameRe = regexp.MustCompile(`^(common|detect|binary|packages|modes|agent)\.sh$`)

func (s *Server) handleInstallerFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !installerNameRe.MatchString(name) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	b, err := installerFS.ReadFile("installer/" + name)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(b)
}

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
