// Package proto is the wire framing shared by server and agent.
package proto

// Header is a single JSON line sent as the first bytes of every yamux stream
// opened by the server, before raw payload bytes.
type Header struct {
	Kind string `json:"kind"` // "vnc" | "ssh" | "files" | "webrtc"
}

// WebRTCMessage carries signaling data over the authenticated yamux tunnel.
type WebRTCMessage struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	SDP       string `json:"sdp,omitempty"`
	Candidate string `json:"candidate,omitempty"`
	Quality   int    `json:"quality,omitempty"`
	Error     string `json:"error,omitempty"`
}

// FSRequest is the first JSON line of a "files" stream request.
type FSRequest struct {
	Op   string `json:"op"` // list | download | upload | mkdir | delete
	Path string `json:"path"`
	Size int64  `json:"size,omitempty"`
}

type FSEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
}

type FSList struct {
	Entries []FSEntry `json:"entries,omitempty"`
	Error   string    `json:"error,omitempty"`
}

type FSFile struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Error string `json:"error,omitempty"`
}

type FSResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Metrics is sampled on demand for the device dashboard. Byte units are bytes.
type Metrics struct {
	CPUPercent float64 `json:"cpu_percent"`
	MemUsed    uint64  `json:"mem_used"`
	MemTotal   uint64  `json:"mem_total"`
	SwapUsed   uint64  `json:"swap_used"`
	SwapTotal  uint64  `json:"swap_total"`
	TempC      float64 `json:"temp_c"`
	DiskUsed   uint64  `json:"disk_used"`
	DiskTotal  uint64  `json:"disk_total"`
	UptimeSec  int64   `json:"uptime_sec"`
}
