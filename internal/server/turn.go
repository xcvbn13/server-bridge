package server

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

// turnCredentials implements coturn's use-auth-secret (TURN REST API) scheme.
// The shared secret stays on the server and coturn; browsers only receive a
// short-lived HMAC credential.
func turnCredentials(secret, id string, ttl time.Duration, now time.Time) (username, credential string) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	username = fmt.Sprintf("%d:%s", now.Add(ttl).Unix(), id)
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(username))
	return username, base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func validICEURL(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	for _, prefix := range []string{"stun:", "stuns:", "turn:", "turns:"} {
		if strings.HasPrefix(raw, prefix) {
			return len(raw) > len(prefix)
		}
	}
	return false
}

func iceURLs(raw []string, prefixes ...string) []string {
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if !validICEURL(item) {
			continue
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(item, prefix) {
				out = append(out, item)
				break
			}
		}
	}
	return out
}

// buildICEServers returns separate short-lived TURN credentials for browser
// and agent so coturn quotas track each side independently.
func buildICEServers(cfg Config, sessionID string, now time.Time) (browser, agent []proto.ICEServer, err error) {
	if stun := iceURLs(cfg.STUNURLs, "stun:", "stuns:"); len(stun) > 0 {
		server := proto.ICEServer{URLs: stun}
		browser = append(browser, server)
		agent = append(agent, server)
	}
	turn := iceURLs(cfg.TURNURLs, "turn:", "turns:")
	if len(turn) > 0 && cfg.TURNSharedSecret != "" {
		ttl := cfg.TURNCredentialTTL
		if ttl <= 0 {
			ttl = 10 * time.Minute
		}
		for _, side := range []struct {
			suffix string
			dst    *[]proto.ICEServer
		}{{"browser", &browser}, {"agent", &agent}} {
			user, pass := turnCredentials(cfg.TURNSharedSecret, sessionID+"-"+side.suffix, ttl, now)
			*side.dst = append(*side.dst, proto.ICEServer{URLs: turn, Username: user, Credential: pass})
		}
	}
	if cfg.WebRTCForceTurn && (len(turn) == 0 || cfg.TURNSharedSecret == "") {
		return nil, nil, errors.New("TURN is not configured")
	}
	return browser, agent, nil
}
