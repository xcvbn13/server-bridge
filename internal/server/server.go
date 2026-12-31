package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Addr              string
	DatabaseURL       string
	WebDir            string
	Version           string
	SecureCookies     bool
	AllowRegistration bool
	AdminUsername     string
	AdminPassword     string
	MaxUploadMB       int64
	STUNURLs          []string
	TURNURLs          []string
	TURNSharedSecret  string
	TURNCredentialTTL time.Duration
	WebRTCForceTurn   bool
	WebRTCForceVNC    bool
	ManagementModules bool
}

const defaultVersion = "v0.7.1"

func loadConfig() Config {
	turnTTL := envInt("TURN_TTL", 600)
	managementModules := envBool("MANAGEMENT_MODULES", true)
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MANAGEMENT_MODULES"))) {
	case "off", "no", "disabled":
		managementModules = false
	}
	if turnTTL < 60 {
		turnTTL = 60
	}
	return Config{
		Addr:              env("ADDR", ":8080"),
		DatabaseURL:       env("DATABASE_URL", "postgres://server-bridge:server-bridge@localhost:5432/server-bridge?sslmode=disable"),
		WebDir:            env("WEB_DIR", "web/dist"),
		Version:           env("APP_VERSION", defaultVersion),
		SecureCookies:     envBool("SECURE_COOKIES", true),
		AllowRegistration: envBool("ALLOW_REGISTRATION", false),
		AdminUsername:     env("ADMIN_USERNAME", ""),
		AdminPassword:     env("ADMIN_PASSWORD", ""),
		MaxUploadMB:       envInt("MAX_UPLOAD_MB", 75),
		STUNURLs:          envList("STUN_URL"),
		TURNURLs:          envList("TURN_URL"),
		TURNSharedSecret:  env("TURN_SHARED_SECRET", ""),
		TURNCredentialTTL: time.Duration(turnTTL) * time.Second,
		WebRTCForceTurn:   envBool("WEBRTC_FORCE_TURN", false),
		WebRTCForceVNC:    envBool("WEBRTC_FORCE_VNC", false),
		ManagementModules: managementModules,
	}
}

type Server struct {
	store       *Store
	hub         *Hub
	cfg         Config
	webRTC      *webRTCHub
	webrtcRate  *rateLimiter
	clipRate    *rateLimiter
	serviceRate *rateLimiter
	dockerRate  *rateLimiter
	processRate *rateLimiter
	limitOnce   sync.Once
}

// Run starts the HTTP server. Blocking.
func Run() {
	cfg := loadConfig()
	if cfg.WebRTCForceTurn && (len(cfg.TURNURLs) == 0 || cfg.TURNSharedSecret == "") {
		log.Fatal("WEBRTC_FORCE_TURN requires TURN_URL and TURN_SHARED_SECRET")
	}
	ctx := context.Background()
	store, err := NewStore(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer store.Close()

	s := &Server{
		store:       store,
		hub:         NewHub(),
		cfg:         cfg,
		webRTC:      newWebRTCHub(),
		webrtcRate:  newRateLimiter(webrtcTicketRate, webrtcTicketBurst),
		clipRate:    newRateLimiter(10, 20),
		serviceRate: newRateLimiter(10.0/60.0, 10),
		dockerRate:  newRateLimiter(20.0/60.0, 10),
		processRate: newRateLimiter(10.0/60.0, 10),
	}
	if err := s.seedAdmin(ctx); err != nil {
		log.Fatalf("seed admin: %v", err)
	}
	mux := http.NewServeMux()
	s.routes(mux)

	log.Printf("Server Bridge server on %s (web=%s)", cfg.Addr, cfg.WebDir)
	if err := http.ListenAndServe(cfg.Addr, s.withUser(mux)); err != nil {
		log.Fatal(err)
	}
}

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/version", s.handleVersion)
	mux.HandleFunc("GET /api/client-config", s.handleClientConfig)
	mux.HandleFunc("POST /api/auth/register", s.handleRegister)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/me", s.requireUser(s.handleMe))
	mux.HandleFunc("GET /api/users", s.requireAdmin(s.handleUsers))
	mux.HandleFunc("POST /api/users", s.requireAdmin(s.handleCreateUser))
	mux.HandleFunc("PATCH /api/users/{id}", s.requireAdmin(s.handleUpdateUser))
	mux.HandleFunc("DELETE /api/users/{id}", s.requireAdmin(s.handleDeleteUser))
	mux.HandleFunc("POST /api/users/{id}/password", s.requireAdmin(s.handleResetPassword))

	mux.HandleFunc("GET /api/devices", s.requireUser(s.handleDevices))
	mux.HandleFunc("PATCH /api/devices/{id}", s.requireUser(s.handleRenameDevice))
	mux.HandleFunc("DELETE /api/devices/{id}", s.requireUser(s.handleDeleteDevice))
	mux.HandleFunc("POST /api/devices/{id}/personal", s.requireUser(s.handleDeviceToPersonal))
	mux.HandleFunc("POST /api/join-tokens", s.requireUser(s.handleJoinTokens))
	mux.HandleFunc("POST /api/enroll", s.handleEnroll)

	mux.HandleFunc("GET /api/groups", s.requireUser(s.handleGroups))
	mux.HandleFunc("POST /api/groups", s.requireUser(s.handleCreateGroup))
	mux.HandleFunc("GET /api/groups/{id}", s.requireUser(s.handleGroup))
	mux.HandleFunc("POST /api/groups/{id}/members", s.requireUser(s.handleAddGroupMember))
	mux.HandleFunc("POST /api/groups/{id}/devices", s.requireUser(s.handleAddGroupDevice))
	mux.HandleFunc("DELETE /api/groups/{id}/members/{userId}", s.requireUser(s.handleRemoveGroupMember))

	mux.HandleFunc("GET /agent", s.handleAgent)
	mux.HandleFunc("GET /download/{name}", s.handleDownload)
	mux.HandleFunc("GET /installer/{name}", s.handleInstallerFile)
	mux.HandleFunc("GET /api/devices/{id}/fs/list", s.requireUser(s.handleFSList))
	mux.HandleFunc("GET /api/devices/{id}/fs/download", s.requireUser(s.handleFSDownload))
	mux.HandleFunc("POST /api/devices/{id}/fs/upload", s.requireUser(s.handleFSUpload))
	mux.HandleFunc("POST /api/devices/{id}/fs/mkdir", s.requireUser(s.handleFSMkdir))
	mux.HandleFunc("GET /api/devices/{id}/fs/delete", s.requireUser(s.handleFSDelete))
	mux.HandleFunc("POST /api/devices/{id}/fs/delete", s.requireUser(s.handleFSDelete))
	mux.HandleFunc("GET /api/devices/{id}/metrics", s.requireUser(s.handleMetrics))
	mux.HandleFunc("GET /api/devices/{id}/clipboard", s.requireUser(s.handleClipboardGet))
	mux.HandleFunc("POST /api/devices/{id}/clipboard", s.requireUser(s.handleClipboardSet))
	mux.HandleFunc("GET /api/devices/{id}/latency", s.requireUser(s.handleLatency))
	mux.HandleFunc("GET /api/devices/{id}/services", s.requireUser(s.handleServicesList))
	mux.HandleFunc("GET /api/devices/{id}/services/{unit}", s.requireUser(s.handleServiceGet))
	mux.HandleFunc("GET /api/devices/{id}/services/{unit}/logs", s.requireUser(s.handleServiceLogs))
	mux.HandleFunc("POST /api/devices/{id}/services/{unit}/action", s.requireUser(s.handleServiceAction))
	mux.HandleFunc("GET /api/devices/{id}/processes", s.requireUser(s.handleProcessesList))
	mux.HandleFunc("POST /api/devices/{id}/processes/{pid}/kill", s.requireUser(s.handleProcessKill))
	mux.HandleFunc("GET /api/devices/{id}/docker/overview", s.requireUser(s.handleDockerOverview))
	mux.HandleFunc("GET /api/devices/{id}/docker/containers", s.requireUser(s.handleDockerContainers))
	mux.HandleFunc("GET /api/devices/{id}/docker/containers/{cid}", s.requireUser(s.handleDockerInspect))
	mux.HandleFunc("GET /api/devices/{id}/docker/containers/{cid}/logs", s.requireUser(s.handleDockerLogs))
	mux.HandleFunc("GET /api/devices/{id}/docker/containers/{cid}/stats", s.requireUser(s.handleDockerStats))
	mux.HandleFunc("POST /api/devices/{id}/docker/containers/{cid}/action", s.requireUser(s.handleDockerAction))
	mux.HandleFunc("GET /api/devices/{id}/docker/images", s.requireUser(s.handleDockerImages))
	mux.HandleFunc("GET /api/devices/{id}/docker/images/{iid}", s.requireUser(s.handleDockerImageInspect))
	mux.HandleFunc("DELETE /api/devices/{id}/docker/images/{iid}", s.requireUser(s.handleDockerImageRemove))
	mux.HandleFunc("GET /api/devices/{id}/docker/volumes", s.requireUser(s.handleDockerVolumes))
	mux.HandleFunc("GET /api/devices/{id}/docker/volumes/{name}", s.requireUser(s.handleDockerVolumeInspect))
	mux.HandleFunc("POST /api/devices/{id}/docker/volumes", s.requireUser(s.handleDockerVolumeCreate))
	mux.HandleFunc("DELETE /api/devices/{id}/docker/volumes/{name}", s.requireUser(s.handleDockerVolumeRemove))
	mux.HandleFunc("GET /api/devices/{id}/docker/networks", s.requireUser(s.handleDockerNetworks))
	mux.HandleFunc("GET /api/devices/{id}/docker/networks/{nid}", s.requireUser(s.handleDockerNetworkInspect))
	mux.HandleFunc("POST /api/devices/{id}/docker/networks", s.requireUser(s.handleDockerNetworkCreate))
	mux.HandleFunc("DELETE /api/devices/{id}/docker/networks/{nid}", s.requireUser(s.handleDockerNetworkRemove))
	mux.HandleFunc("GET /api/devices/{id}/docker/compose", s.requireUser(s.handleDockerComposeList))
	mux.HandleFunc("GET /api/devices/{id}/docker/compose/{project}", s.requireUser(s.handleDockerComposeGet))
	mux.HandleFunc("GET /api/devices/{id}/docker/compose/{project}/logs", s.requireUser(s.handleDockerComposeLogs))
	mux.HandleFunc("POST /api/devices/{id}/docker/compose/{project}/action", s.requireUser(s.handleDockerComposeAction))
	mux.HandleFunc("GET /api/devices/{id}/logs", s.requireUser(s.handleLogsQuery))
	mux.HandleFunc("GET /api/devices/{id}/logs/stream", s.requireUser(s.handleLogsStream))
	mux.HandleFunc("POST /api/devices/{id}/webrtc/session", s.requireUser(s.handleWebRTCSession))
	mux.HandleFunc("GET /api/devices/{id}/webrtc", s.requireUser(s.handleWebRTC))
	mux.HandleFunc("GET /api/devices/{id}/{kind}", s.requireUser(s.handleStream))

	// Static web app with SPA fallback.
	mux.Handle("GET /", spaHandler(s.cfg.WebDir))
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"version": s.cfg.Version})
}

func (s *Server) handleClientConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"webrtc_primary": !s.cfg.WebRTCForceVNC,
		"force_vnc":      s.cfg.WebRTCForceVNC,
		"force_turn":     s.cfg.WebRTCForceTurn,
	})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username, Password string }
	if !readJSON(w, r, &body) {
		return
	}
	count, err := s.store.CountUsers(r.Context())
	if err != nil {
		writeError(w, 500, "db error")
		return
	}
	if !s.cfg.AllowRegistration {
		writeError(w, 403, "registration disabled; ask an admin to create your account")
		return
	}
	if !validUsername(body.Username) {
		writeError(w, 400, "username: 3-32 chars, letters/digits/._- only")
		return
	}
	if !validPassword(body.Password) {
		writeError(w, 400, "password must be at least 8 characters")
		return
	}
	role := "user"
	if count == 0 {
		role = "admin"
	}
	u, err := s.store.CreateUser(r.Context(), body.Username, hashPassword(body.Password), role)
	if err != nil {
		writeError(w, 400, "username already taken")
		return
	}
	if err := s.setSession(w, u.ID); err != nil {
		writeError(w, 500, "session error")
		return
	}
	writeJSON(w, 201, map[string]any{"id": u.ID, "username": u.Username, "role": u.Role})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username, Password string }
	if !readJSON(w, r, &body) {
		return
	}
	u, err := s.store.UserByUsername(r.Context(), body.Username)
	if err != nil || !verifyPassword(u.PasswordHash, body.Password) {
		writeError(w, 401, "invalid username or password")
		return
	}
	if err := s.setSession(w, u.ID); err != nil {
		writeError(w, 500, "session error")
		return
	}
	writeJSON(w, 200, map[string]any{"id": u.ID, "username": u.Username, "role": u.Role})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.store.DeleteSession(r.Context(), sha256Hex(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r.Context())
	writeJSON(w, 200, map[string]any{"id": u.ID, "username": u.Username, "role": u.Role})
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r.Context())
	devices, err := s.store.DevicesForUser(r.Context(), u.ID, u.Role == "admin")
	if err != nil {
		writeError(w, 500, "db error")
		return
	}
	out := make([]map[string]any, 0, len(devices))
	for _, d := range devices {
		_, online := s.hub.Get(d.ID)
		manage, _ := s.store.CanManageDevice(r.Context(), u, d)
		ownerUser, ownerGroup := "", ""
		if d.OwnerUserID != nil {
			ownerUser = *d.OwnerUserID
		}
		if d.OwnerGroupID != nil {
			ownerGroup = *d.OwnerGroupID
		}
		out = append(out, map[string]any{
			"id": d.ID, "name": d.Name, "hostname": d.Hostname, "os": d.OS,
			"online": online, "last_seen": d.LastSeen, "can_manage": manage,
			"owner_user_id": ownerUser, "owner_group_id": ownerGroup,
		})
	}
	writeJSON(w, 200, out)
}

// deviceForManage resolves the device and checks the caller may rename/delete
// it. It writes the error response itself.
func (s *Server) deviceForManage(w http.ResponseWriter, r *http.Request) (User, Device, bool) {
	u, _ := userFrom(r.Context())
	d, err := s.store.DeviceByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "device not found")
		return User{}, Device{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return User{}, Device{}, false
	}
	ok, err := s.store.CanManageDevice(r.Context(), u, d)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return User{}, Device{}, false
	}
	if !ok {
		writeError(w, http.StatusForbidden, "only the device or group owner can manage it")
		return User{}, Device{}, false
	}
	return u, d, true
}

func (s *Server) handleRenameDevice(w http.ResponseWriter, r *http.Request) {
	u, d, ok := s.deviceForManage(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 64 {
		writeError(w, http.StatusBadRequest, "name must be 1-64 characters")
		return
	}
	if err := s.store.RenameDevice(r.Context(), d.ID, name); err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	s.store.Audit(r.Context(), u.ID, d.ID, "device.rename")
	writeJSON(w, 200, map[string]any{"id": d.ID, "name": name})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	u, d, ok := s.deviceForManage(w, r)
	if !ok {
		return
	}
	if sess, online := s.hub.Get(d.ID); online {
		_ = sess.Close()
	}
	// Audit first: deleting the device nulls audit_log.device_id via FK.
	s.store.Audit(r.Context(), u.ID, d.ID, "device.delete")
	if err := s.store.DeleteDevice(r.Context(), d.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDeviceToPersonal moves a group-owned device back under the caller's
// account. Requires manage rights (group owner or admin).
func (s *Server) handleDeviceToPersonal(w http.ResponseWriter, r *http.Request) {
	u, d, ok := s.deviceForManage(w, r)
	if !ok {
		return
	}
	if d.OwnerGroupID == nil {
		writeError(w, http.StatusBadRequest, "device is not owned by a group")
		return
	}
	if err := s.store.MoveDeviceToUser(r.Context(), d.ID, u.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	s.store.Audit(r.Context(), u.ID, d.ID, "device.personal")
	writeJSON(w, http.StatusOK, map[string]any{"id": d.ID})
}

func (s *Server) handleJoinTokens(w http.ResponseWriter, r *http.Request) {
	u, _ := userFrom(r.Context())
	var body struct {
		OwnerUserID  string `json:"owner_user_id"`
		OwnerGroupID string `json:"owner_group_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body) // empty body = self

	ownerUser, ownerGroup := &u.ID, (*string)(nil)
	if body.OwnerGroupID != "" {
		if u.Role != "admin" {
			ok, err := s.store.IsGroupOwner(r.Context(), body.OwnerGroupID, u.ID)
			if err != nil {
				writeError(w, 500, "db error")
				return
			}
			if !ok {
				writeError(w, 403, "only the group owner can enroll devices into it")
				return
			}
		}
		ownerGroup, ownerUser = &body.OwnerGroupID, nil
	} else if body.OwnerUserID != "" && u.Role == "admin" {
		ownerUser = &body.OwnerUserID
	}

	token := randHex(24)
	expires := time.Now().Add(24 * time.Hour)
	if err := s.store.CreateJoinToken(r.Context(), sha256Hex(token), ownerUser, ownerGroup, expires); err != nil {
		writeError(w, 500, "db error")
		return
	}
	writeJSON(w, 201, map[string]any{"token": token, "expires_at": expires})
}

func (s *Server) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Name     string `json:"name"`
		Hostname string `json:"hostname"`
		OS       string `json:"os"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Token == "" {
		writeError(w, 400, "token required")
		return
	}
	name := body.Name
	if name == "" {
		name = body.Hostname
	}
	if name == "" {
		name = "server"
	}
	secret := randHex(32)
	id, err := s.store.EnrollDevice(r.Context(), sha256Hex(body.Token), name, body.Hostname, body.OS, sha256Hex(secret))
	if err != nil {
		switch {
		case errors.Is(err, ErrTokenUsed), errors.Is(err, ErrTokenExpired):
			writeError(w, 400, err.Error())
		case errors.Is(err, ErrNotFound):
			writeError(w, 400, "invalid token")
		default:
			writeError(w, 500, "db error")
		}
		return
	}
	writeJSON(w, 201, map[string]any{"device_id": id, "secret": secret})
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envList(k string) []string {
	var out []string
	for _, item := range strings.FieldsFunc(os.Getenv(k), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func envBool(k string, def bool) bool {
	if v := os.Getenv(k); v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
	}
	return def
}

func envInt(k string, def int64) int64 {
	if v := os.Getenv(k); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err == nil && n >= 0 {
			return n
		}
	}
	return def
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeError(w, 400, "invalid json")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// spaHandler serves static files and falls back to index.html for client routes.
func spaHandler(dir string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := filepath.Join(dir, filepath.Clean(r.URL.Path))
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, "index.html"))
	})
}
