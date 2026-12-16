package server

import "testing"

func TestValidRole(t *testing.T) {
	for _, role := range []string{"admin", "user"} {
		if !validRole(role) {
			t.Fatalf("validRole(%q) = false", role)
		}
	}
	for _, role := range []string{"", "owner", "ADMIN"} {
		if validRole(role) {
			t.Fatalf("validRole(%q) = true", role)
		}
	}
}

func TestDemotesLastAdmin(t *testing.T) {
	if !demotesLastAdmin("admin", "user", 1) {
		t.Fatal("demoting last admin must be blocked")
	}
	if demotesLastAdmin("admin", "user", 2) {
		t.Fatal("demoting admin with another admin remains must be allowed")
	}
	if demotesLastAdmin("user", "user", 1) {
		t.Fatal("editing a regular user must not be treated as demotion")
	}
	if demotesLastAdmin("admin", "admin", 1) {
		t.Fatal("keeping admin role must not be treated as demotion")
	}
}
