package server

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"testing"
	"time"
)

func TestTurnCredentials(t *testing.T) {
	now := time.Unix(1700000000, 0)
	user, pass := turnCredentials("secret", "browser", 10*time.Minute, now)
	if user != "1700000600:browser" {
		t.Fatalf("username = %q", user)
	}
	mac := hmac.New(sha1.New, []byte("secret"))
	_, _ = mac.Write([]byte(user))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if pass != want {
		t.Fatalf("credential = %q want %q", pass, want)
	}
}

func TestBuildICEServers(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cfg := Config{
		STUNURLs:          []string{"stun:turn.example.com:3478", "bad url", "http://x"},
		TURNURLs:          []string{"turn:turn.example.com:3478?transport=udp", "turns:turn.example.com:443?transport=tcp"},
		TURNSharedSecret:  "secret",
		TURNCredentialTTL: 10 * time.Minute,
	}
	browser, agent, err := buildICEServers(cfg, "sess", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(browser) != 2 || len(agent) != 2 {
		t.Fatalf("browser=%+v agent=%+v", browser, agent)
	}
	if len(browser[0].URLs) != 1 || browser[0].URLs[0] != "stun:turn.example.com:3478" {
		t.Fatalf("stun urls = %+v", browser[0].URLs)
	}
	if len(browser[1].URLs) != 2 || browser[1].Username == "" || browser[1].Credential == "" {
		t.Fatalf("browser turn = %+v", browser[1])
	}
	if browser[1].Username == agent[1].Username || browser[1].Credential == agent[1].Credential {
		t.Fatalf("browser and agent share credentials: %+v %+v", browser[1], agent[1])
	}
	if browser[1].Username != "1700000600:sess-browser" || agent[1].Username != "1700000600:sess-agent" {
		t.Fatalf("usernames = %q %q", browser[1].Username, agent[1].Username)
	}
}

func TestBuildICEServersNoOpenRelay(t *testing.T) {
	cfg := Config{TURNURLs: []string{"turn:turn.example.com:3478"}}
	browser, _, err := buildICEServers(cfg, "sess", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(browser) != 0 {
		t.Fatalf("TURN without shared secret was exposed: %+v", browser)
	}
	cfg.WebRTCForceTurn = true
	if _, _, err := buildICEServers(cfg, "sess", time.Now()); err == nil {
		t.Fatal("force TURN without configured TURN accepted")
	}
}

func TestICEURLValidation(t *testing.T) {
	valid := []string{"stun:a:3478", "stuns:a:443", "turn:a:3478?transport=tcp", "turns:a:443"}
	for _, raw := range valid {
		if !validICEURL(raw) {
			t.Errorf("%q rejected", raw)
		}
	}
	invalid := []string{"", "http://a", "turn:", "turn:a b", "turn:a\nb"}
	for _, raw := range invalid {
		if validICEURL(raw) {
			t.Errorf("%q accepted", raw)
		}
	}
}

func TestTURNConfigRequiresSecret(t *testing.T) {
	// buildICEServers must never mint TURN credentials from an empty secret.
	browser, agent, err := buildICEServers(Config{TURNURLs: []string{"turn:a:3478"}}, "s", time.Now())
	if err != nil || len(browser) != 0 || len(agent) != 0 {
		t.Fatalf("browser=%+v agent=%+v err=%v", browser, agent, err)
	}
}
