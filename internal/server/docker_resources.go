package server

import (
	"net/http"
	"strings"
)

func (s *Server) handleDockerImages(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.images.list", nil, false, "open:docker")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerImageInspect(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.images.inspect", map[string]string{"image": r.PathValue("iid")}, false, "docker.inspect")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerImageRemove(w http.ResponseWriter, r *http.Request) {
	if !s.allowDockerAction(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "docker action rate limit exceeded")
		return
	}
	data, ok := s.manageCall(w, r, "docker.images.remove", map[string]string{"image": r.PathValue("iid")}, true, "docker.image.remove")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerVolumes(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.volumes.list", nil, false, "open:docker")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerVolumeInspect(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.volumes.inspect", map[string]string{"volume": r.PathValue("name")}, false, "docker.inspect")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerVolumeCreate(w http.ResponseWriter, r *http.Request) {
	if !s.allowDockerAction(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "docker action rate limit exceeded")
		return
	}
	var body struct {
		Name   string `json:"name"`
		Driver string `json:"driver"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	data, ok := s.manageCall(w, r, "docker.volumes.create", map[string]string{
		"name": strings.TrimSpace(body.Name), "driver": strings.TrimSpace(body.Driver),
	}, true, "docker.volume.create")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerVolumeRemove(w http.ResponseWriter, r *http.Request) {
	if !s.allowDockerAction(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "docker action rate limit exceeded")
		return
	}
	data, ok := s.manageCall(w, r, "docker.volumes.remove", map[string]string{"volume": r.PathValue("name")}, true, "docker.volume.remove")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerNetworks(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.networks.list", nil, false, "open:docker")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerNetworkInspect(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "docker.networks.inspect", map[string]string{"network": r.PathValue("nid")}, false, "docker.inspect")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerNetworkCreate(w http.ResponseWriter, r *http.Request) {
	if !s.allowDockerAction(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "docker action rate limit exceeded")
		return
	}
	var body struct {
		Name   string `json:"name"`
		Driver string `json:"driver"`
		Subnet string `json:"subnet"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	data, ok := s.manageCall(w, r, "docker.networks.create", map[string]string{
		"name": strings.TrimSpace(body.Name), "driver": strings.TrimSpace(body.Driver), "subnet": strings.TrimSpace(body.Subnet),
	}, true, "docker.network.create")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleDockerNetworkRemove(w http.ResponseWriter, r *http.Request) {
	if !s.allowDockerAction(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "docker action rate limit exceeded")
		return
	}
	data, ok := s.manageCall(w, r, "docker.networks.remove", map[string]string{"network": r.PathValue("nid")}, true, "docker.network.remove")
	if !ok {
		return
	}
	writeManageData(w, data)
}
