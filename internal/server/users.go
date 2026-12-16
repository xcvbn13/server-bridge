package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
)

// seedAdmin creates the first admin from ADMIN_USERNAME/ADMIN_PASSWORD when the
// users table is empty. Public registration is closed by default, so this is the
// intended way to bootstrap a deployment.
func (s *Server) seedAdmin(ctx context.Context) error {
	if s.cfg.AdminUsername == "" && s.cfg.AdminPassword == "" {
		n, err := s.store.CountUsers(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			log.Printf("warning: no users yet; set ADMIN_USERNAME and ADMIN_PASSWORD (or ALLOW_REGISTRATION=true) to create the first admin")
		}
		return nil
	}
	if !validUsername(s.cfg.AdminUsername) {
		return fmt.Errorf("ADMIN_USERNAME: 3-32 chars, letters/digits/._- only")
	}
	if !validPassword(s.cfg.AdminPassword) {
		return fmt.Errorf("ADMIN_PASSWORD must be at least 8 characters")
	}
	n, err := s.store.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	u, err := s.store.CreateUser(ctx, s.cfg.AdminUsername, hashPassword(s.cfg.AdminPassword), "admin")
	if err != nil {
		return err
	}
	log.Printf("seeded admin user %q", u.Username)
	return nil
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	writeJSON(w, 200, users)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Role == "" {
		body.Role = "user"
	}
	if !validRole(body.Role) {
		writeError(w, http.StatusBadRequest, "role must be admin or user")
		return
	}
	if !validUsername(body.Username) {
		writeError(w, http.StatusBadRequest, "username: 3-32 chars, letters/digits/._- only")
		return
	}
	if !validPassword(body.Password) {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	u, err := s.store.CreateUser(r.Context(), body.Username, hashPassword(body.Password), body.Role)
	if err != nil {
		writeError(w, http.StatusBadRequest, "username already taken")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": u.ID, "username": u.Username, "role": u.Role})
}

func validRole(role string) bool { return role == "admin" || role == "user" }

// demotesLastAdmin reports whether changing targetRole to newRole would remove
// the only remaining administrator.
func demotesLastAdmin(targetRole, newRole string, adminCount int) bool {
	return targetRole == "admin" && newRole != "admin" && adminCount <= 1
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Role     string `json:"role"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if !validUsername(body.Username) {
		writeError(w, http.StatusBadRequest, "username: 3-32 chars, letters/digits/._- only")
		return
	}
	if !validRole(body.Role) {
		writeError(w, http.StatusBadRequest, "role must be admin or user")
		return
	}
	id := r.PathValue("id")
	target, err := s.store.UserByID(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	if target.Role == "admin" && body.Role != "admin" {
		n, err := s.store.CountAdmins(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "db error")
			return
		}
		if demotesLastAdmin(target.Role, body.Role, n) {
			writeError(w, http.StatusBadRequest, "cannot demote the last admin")
			return
		}
	}
	if err := s.store.UpdateUser(r.Context(), id, body.Username, body.Role); err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusBadRequest, "username already taken")
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "username": body.Username, "role": body.Role})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	me, _ := userFrom(r.Context())
	id := r.PathValue("id")
	if id == me.ID {
		writeError(w, http.StatusBadRequest, "cannot delete your own account")
		return
	}
	target, err := s.store.UserByID(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	if target.Role == "admin" {
		n, err := s.store.CountAdmins(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "db error")
			return
		}
		if n <= 1 {
			writeError(w, http.StatusBadRequest, "cannot delete the last admin")
			return
		}
	}
	if err := s.store.DeleteUser(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !validPassword(body.Password) {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	err := s.store.UpdatePassword(r.Context(), r.PathValue("id"), hashPassword(body.Password))
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
