package server

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

// authorizeManageDevice checks device access and management rights, plus online
// presence. Only owner/group owner/admin can mutate device resources.
func (s *Server) authorizeManageDevice(w http.ResponseWriter, r *http.Request) (User, Device, bool) {
	u, device, _, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return User{}, Device{}, false
	}
	manage, err := s.store.CanManageDevice(r.Context(), u, device)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return User{}, Device{}, false
	}
	if !manage {
		writeError(w, http.StatusForbidden, "only the device or group owner can manage it")
		return User{}, Device{}, false
	}
	return u, device, true
}

// manageCall opens a management stream, sends one structured request, and
// returns the decoded data payload. On failure it writes the HTTP error.
func (s *Server) manageCall(w http.ResponseWriter, r *http.Request, op string, args any, mutate bool, audit string) (json.RawMessage, bool) {
	if !s.cfg.ManagementModules {
		writeError(w, http.StatusServiceUnavailable, "management modules disabled")
		return nil, false
	}
	var (
		u      User
		device Device
		ok     bool
	)
	if mutate {
		u, device, ok = s.authorizeManageDevice(w, r)
	} else {
		u, device, _, ok = s.authorizeDevice(w, r, r.PathValue("id"))
	}
	if !ok {
		return nil, false
	}
	sess, online := s.hub.Get(device.ID)
	if !online {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return nil, false
	}
	stream, err := openStream(sess, "manage")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return nil, false
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(35 * time.Second))
	req := proto.ManageRequest{Op: op}
	if args != nil {
		raw, err := json.Marshal(args)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid arguments")
			return nil, false
		}
		req.Args = raw
	}
	line, err := json.Marshal(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return nil, false
	}
	if _, err := stream.Write(append(line, '\n')); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return nil, false
	}
	respLine, err := bufio.NewReader(stream).ReadBytes('\n')
	if err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return nil, false
	}
	var res proto.ManageResponse
	if err := json.Unmarshal(respLine, &res); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return nil, false
	}
	if !res.OK {
		writeError(w, manageErrorStatus(res.Error), res.Error)
		return nil, false
	}
	if audit != "" {
		s.store.Audit(r.Context(), u.ID, device.ID, audit)
	}
	return res.Data, true
}

func manageErrorStatus(msg string) int {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "invalid"), strings.Contains(lower, "unsupported"), strings.Contains(lower, "must be"):
		return http.StatusBadRequest
	case strings.Contains(lower, "not found"), strings.Contains(lower, "no such"), strings.Contains(lower, "not loaded"):
		return http.StatusNotFound
	default:
		return http.StatusBadGateway
	}
}

func writeManageData(w http.ResponseWriter, data json.RawMessage) {
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleServicesList(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "services.list", nil, false, "open:services")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleServiceGet(w http.ResponseWriter, r *http.Request) {
	data, ok := s.manageCall(w, r, "services.get", map[string]string{"unit": r.PathValue("unit")}, false, "open:services")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) handleServiceLogs(w http.ResponseWriter, r *http.Request) {
	lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	data, ok := s.manageCall(w, r, "services.logs", map[string]any{
		"unit":  r.PathValue("unit"),
		"lines": lines,
	}, false, "open:service-logs")
	if !ok {
		return
	}
	writeManageData(w, data)
}

func (s *Server) allowDockerAction(r *http.Request, deviceID string) bool {
	s.ensureLimiters()
	u, _ := userFrom(r.Context())
	return s.dockerRate.allow("docker:" + u.ID + ":" + deviceID)
}

func (s *Server) allowServiceAction(r *http.Request, deviceID string) bool {
	s.ensureLimiters()
	u, _ := userFrom(r.Context())
	return s.serviceRate.allow("service:" + u.ID + ":" + deviceID)
}

func (s *Server) handleServiceAction(w http.ResponseWriter, r *http.Request) {
	if !s.allowServiceAction(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "service action rate limit exceeded")
		return
	}
	var body proto.ServiceActionRequest
	if !readJSON(w, r, &body) {
		return
	}
	action := strings.TrimSpace(body.Action)
	data, ok := s.manageCall(w, r, "services.action", map[string]string{
		"unit":   r.PathValue("unit"),
		"action": action,
	}, true, "service."+action)
	if !ok {
		return
	}
	writeManageData(w, data)
}
