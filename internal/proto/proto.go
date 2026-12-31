// Package proto is the wire framing shared by server and agent.
package proto

import "encoding/json"

// Header is a single JSON line sent as the first bytes of every yamux stream
// opened by the server, before raw payload bytes.
type Header struct {
	Kind      string `json:"kind"` // "vnc" | "ssh" | "resize" | "files" | "webrtc" | "manage" | "logs"
	SessionID string `json:"session_id,omitempty"`
	Cols      int    `json:"cols,omitempty"`
	Rows      int    `json:"rows,omitempty"`
}

// ManageRequest is one structured management operation sent over a "manage"
// yamux stream. Ops are fixed strings; Args carries operation-specific JSON.
type ManageRequest struct {
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args,omitempty"`
}

// ManageResponse is the reply to a ManageRequest.
type ManageResponse struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

type LogEntry struct {
	Timestamp string `json:"timestamp,omitempty"`
	Source    string `json:"source,omitempty"`
	Level     string `json:"level"`
	Unit      string `json:"unit,omitempty"`
	Container string `json:"container,omitempty"`
	Message   string `json:"message"`
}

type ServiceUnit struct {
	Name          string `json:"name"`
	LoadState     string `json:"load_state"`
	ActiveState   string `json:"active_state"`
	SubState      string `json:"sub_state"`
	Description   string `json:"description,omitempty"`
	UnitFileState string `json:"unit_file_state,omitempty"`
}

type ServiceList struct {
	Units []ServiceUnit `json:"units"`
}

type ServiceDetail struct {
	Name                   string   `json:"name"`
	Description            string   `json:"description,omitempty"`
	LoadState              string   `json:"load_state,omitempty"`
	ActiveState            string   `json:"active_state,omitempty"`
	SubState               string   `json:"sub_state,omitempty"`
	UnitFileState          string   `json:"unit_file_state,omitempty"`
	FragmentPath           string   `json:"fragment_path,omitempty"`
	DropInPaths            []string `json:"drop_in_paths,omitempty"`
	MainPID                int      `json:"main_pid"`
	ExecMainStartTimestamp string   `json:"exec_main_start_timestamp,omitempty"`
	MemoryCurrent          uint64   `json:"memory_current"`
	CPUUsageNSec           uint64   `json:"cpu_usage_nsec"`
	Restart                string   `json:"restart,omitempty"`
	RestartUSec            string   `json:"restart_usec,omitempty"`
	Requires               []string `json:"requires,omitempty"`
	Wants                  []string `json:"wants,omitempty"`
	After                  []string `json:"after,omitempty"`
	Before                 []string `json:"before,omitempty"`
}

type ServiceActionRequest struct {
	Action string `json:"action"`
}

type ServiceActionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

type ServiceLogs struct {
	Entries []LogEntry `json:"entries"`
}

type ProcessInfo struct {
	PID         int     `json:"pid"`
	PPID        int     `json:"ppid"`
	Name        string  `json:"name"`
	User        string  `json:"user"`
	UID         uint32  `json:"uid"`
	Command     string  `json:"command,omitempty"`
	State       string  `json:"state,omitempty"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemoryBytes uint64  `json:"memory_bytes"`
	Threads     int     `json:"threads,omitempty"`
}

type ProcessList struct {
	Processes []ProcessInfo `json:"processes"`
}

type ProcessActionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

const (
	DefaultTerminalCols = 120
	DefaultTerminalRows = 40
	MinTerminalCols     = 20
	MaxTerminalCols     = 300
	MinTerminalRows     = 5
	MaxTerminalRows     = 100
)

// NormalizeTerminalSize clamps browser resize values and fills missing ones
// with the legacy 120x40 PTY size.
func NormalizeTerminalSize(cols, rows int) (int, int) {
	if cols <= 0 {
		cols = DefaultTerminalCols
	}
	if rows <= 0 {
		rows = DefaultTerminalRows
	}
	if cols < MinTerminalCols {
		cols = MinTerminalCols
	}
	if cols > MaxTerminalCols {
		cols = MaxTerminalCols
	}
	if rows < MinTerminalRows {
		rows = MinTerminalRows
	}
	if rows > MaxTerminalRows {
		rows = MaxTerminalRows
	}
	return cols, rows
}

// ClipboardLimit is the single UTF-8 byte limit shared by signaling, HTTP
// fallback, and DataChannel clipboard paths.
const ClipboardLimit = 128 << 10

// ICEServer is the wire form of an RTCIceServer entry.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// WebRTCCapabilities is sent by the agent after the session handshake.
type WebRTCCapabilities struct {
	Protocol       int      `json:"protocol"`
	VideoCodecs    []string `json:"video_codecs,omitempty"`
	DataChannels   bool     `json:"data_channels"`
	UnreliableMove bool     `json:"unreliable_move"`
	Clipboard      bool     `json:"clipboard"`
	ClipboardGet   bool     `json:"clipboard_get"`
	IceRestart     bool     `json:"ice_restart"`
	Stats          bool     `json:"stats"`
	Quality        bool     `json:"quality"`
	FPS            bool     `json:"fps"`
	Scale          bool     `json:"scale"`
}

// WebRTCMessage carries signaling data over the authenticated yamux tunnel.
type WebRTCMessage struct {
	Type         string              `json:"type"`
	SessionID    string              `json:"session_id,omitempty"`
	Protocol     int                 `json:"protocol,omitempty"`
	SDP          string              `json:"sdp,omitempty"`
	Candidate    string              `json:"candidate,omitempty"`
	Quality      int                 `json:"quality,omitempty"`
	FPS          int                 `json:"fps,omitempty"`
	Scale        int                 `json:"scale,omitempty"`
	Error        string              `json:"error,omitempty"`
	ICEServers   []ICEServer         `json:"ice_servers,omitempty"`
	ForceTurn    bool                `json:"force_turn,omitempty"`
	Capabilities *WebRTCCapabilities `json:"capabilities,omitempty"`
}

const (
	WebRTCProtocolVersion = 2
	MinWebRTCFPS          = 5
	MaxWebRTCFPS          = 60
	MinWebRTCScale        = 25
	MaxWebRTCScale        = 100
)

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

type ClipboardRequest struct {
	Op   string `json:"op"` // get | set
	Text string `json:"text,omitempty"`
}

type ClipboardResult struct {
	OK    bool   `json:"ok,omitempty"`
	Text  string `json:"text,omitempty"`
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

type DockerOverview struct {
	Available  bool   `json:"available"`
	Version    string `json:"version,omitempty"`
	OS         string `json:"os,omitempty"`
	Arch       string `json:"arch,omitempty"`
	Containers int    `json:"containers"`
	Running    int    `json:"running"`
	Paused     int    `json:"paused"`
	Stopped    int    `json:"stopped"`
	Images     int    `json:"images"`
}

type DockerPort struct {
	IP          string `json:"ip,omitempty"`
	PrivatePort int    `json:"private_port"`
	PublicPort  int    `json:"public_port,omitempty"`
	Type        string `json:"type,omitempty"`
}

type DockerContainer struct {
	ID      string       `json:"id"`
	Names   []string     `json:"names"`
	Image   string       `json:"image"`
	Command string       `json:"command,omitempty"`
	Created int64        `json:"created"`
	State   string       `json:"state"`
	Status  string       `json:"status"`
	Ports   []DockerPort `json:"ports,omitempty"`
}

type DockerList struct {
	Containers []DockerContainer `json:"containers"`
}

type DockerMount struct {
	Type        string `json:"type,omitempty"`
	Source      string `json:"source,omitempty"`
	Destination string `json:"destination,omitempty"`
	RW          bool   `json:"rw"`
}

type DockerNetwork struct {
	Name      string `json:"name"`
	IPAddress string `json:"ip_address,omitempty"`
	Gateway   string `json:"gateway,omitempty"`
}

type DockerInspect struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Image         string          `json:"image,omitempty"`
	ImageID       string          `json:"image_id,omitempty"`
	Created       string          `json:"created,omitempty"`
	State         string          `json:"state,omitempty"`
	Running       bool            `json:"running"`
	Paused        bool            `json:"paused"`
	Restarting    bool            `json:"restarting"`
	Health        string          `json:"health,omitempty"`
	ExitCode      int             `json:"exit_code"`
	Error         string          `json:"error,omitempty"`
	StartedAt     string          `json:"started_at,omitempty"`
	FinishedAt    string          `json:"finished_at,omitempty"`
	Command       []string        `json:"command,omitempty"`
	Entrypoint    []string        `json:"entrypoint,omitempty"`
	Env           []string        `json:"env,omitempty"`
	WorkingDir    string          `json:"working_dir,omitempty"`
	User          string          `json:"user,omitempty"`
	RestartPolicy string          `json:"restart_policy,omitempty"`
	RestartMax    int             `json:"restart_max,omitempty"`
	Privileged    bool            `json:"privileged"`
	LogDriver     string          `json:"log_driver,omitempty"`
	MemoryLimit   int64           `json:"memory_limit,omitempty"`
	NanoCPUs      int64           `json:"nano_cpus,omitempty"`
	Mounts        []DockerMount   `json:"mounts,omitempty"`
	Networks      []DockerNetwork `json:"networks,omitempty"`
	Ports         []string        `json:"ports,omitempty"`
	Pids          int             `json:"pids,omitempty"`
}

type DockerLogs struct {
	Entries []LogEntry `json:"entries"`
}

type DockerStats struct {
	CPUPercent float64 `json:"cpu_percent"`
	MemUsed    uint64  `json:"mem_used"`
	MemLimit   uint64  `json:"mem_limit"`
	NetRx      uint64  `json:"net_rx"`
	NetTx      uint64  `json:"net_tx"`
	BlockRead  uint64  `json:"block_read"`
	BlockWrite uint64  `json:"block_write"`
	Pids       uint64  `json:"pids"`
}

type DockerActionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

type DockerImage struct {
	ID       string   `json:"id"`
	RepoTags []string `json:"repo_tags,omitempty"`
	Size     int64    `json:"size"`
	Created  int64    `json:"created"`
}

type DockerImageList struct {
	Images []DockerImage `json:"images"`
}

type DockerImageInspect struct {
	ID           string            `json:"id"`
	RepoTags     []string          `json:"repo_tags,omitempty"`
	RepoDigests  []string          `json:"repo_digests,omitempty"`
	Architecture string            `json:"architecture,omitempty"`
	OS           string            `json:"os,omitempty"`
	Size         int64             `json:"size"`
	Created      string            `json:"created,omitempty"`
	LayerCount   int               `json:"layer_count"`
	Labels       map[string]string `json:"labels,omitempty"`
}

type DockerVolume struct {
	Name       string            `json:"name"`
	Driver     string            `json:"driver"`
	Mountpoint string            `json:"mountpoint,omitempty"`
	CreatedAt  string            `json:"created_at,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
}

type DockerVolumeList struct {
	Volumes []DockerVolume `json:"volumes"`
}

type DockerNetworkResource struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Driver     string   `json:"driver"`
	Scope      string   `json:"scope,omitempty"`
	Created    string   `json:"created,omitempty"`
	Subnets    []string `json:"subnets,omitempty"`
	Containers []string `json:"containers,omitempty"`
}

type DockerNetworkList struct {
	Networks []DockerNetworkResource `json:"networks"`
}

type DockerCreateResult struct {
	ID      string `json:"id,omitempty"`
	Warning string `json:"warning,omitempty"`
}

type DockerComposeContainer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image,omitempty"`
	State  string `json:"state,omitempty"`
	Status string `json:"status,omitempty"`
}

type DockerComposeService struct {
	Name       string                   `json:"name"`
	State      string                   `json:"state,omitempty"`
	Containers []DockerComposeContainer `json:"containers"`
}

type DockerComposeProject struct {
	Name        string                 `json:"name"`
	WorkingDir  string                 `json:"working_dir,omitempty"`
	ConfigFiles []string               `json:"config_files,omitempty"`
	Services    []DockerComposeService `json:"services"`
}

type DockerComposeList struct {
	Projects []DockerComposeProject `json:"projects"`
}

type LogQueryResult struct {
	Entries    []LogEntry `json:"entries"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

type LogStreamRequest struct {
	Source string `json:"source"`
	Level  string `json:"level,omitempty"`
	Q      string `json:"q,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}
