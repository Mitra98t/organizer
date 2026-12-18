// Package config: the settings read from the environment, with the same names and defaults as the Node server
// (each variable says which Node file read it). They are read once, when the program starts; tests may change
// the variables before calling Load again.
package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var (
	Port int    // PORT (index.js), default 8080
	Host string // HOST (index.js), default 0.0.0.0
	// DataDir is DATA_DIR (db.js), default ./data, made absolute: accounts.db, the workspaces' databases, uploads/,
	// vapid.json.
	DataDir   string
	UploadDir string // DATA_DIR/uploads (db.js): shared by every workspace, the files have random names
	// ClientIPHeader is CLIENT_IP_HEADER (util.js), lower case: the header with the real client address behind a
	// proxy (cf-connecting-ip behind Cloudflare). When set the access log also trusts cf-ipcountry (access.js).
	ClientIPHeader string
	WorkspaceName  string  // WORKSPACE_NAME (accounts.js): the name of the workspace imported from an old installation
	MaxUploadMB    float64 // MAX_UPLOAD_MB (api.js, folders.js), default 200
	TrashDays      float64 // TRASH_DAYS (trash.js), default 30
	RemoteMaxMB    float64 // REMOTE_MAX_MB (remote.js), default 60
	RemoteAllowLAN bool    // REMOTE_ALLOW_LAN=1 (remote.js)
	FolderWaitMs   float64 // FOLDER_WAIT_MS (folders.js), default 25000
	PushSubject    string  // PUSH_SUBJECT (push.js)
	// DevicesOff is DEVICES=off (new in the Go server): approved devices (package devices) are off whatever the
	// instance's setting says. For a server reachable only at home, and the way back in for an owner who lost every
	// device.
	DevicesOff bool
	// AppRoot is the folder with public/, package.json and CHANGELOG.md (Node finds them next to server/).
	// ORGANIZER_ROOT when set (new in the Go server), otherwise the first folder that has public/ among the
	// executable's folder and its parents, then the working directory and its parents.
	AppRoot string
)

// num is `+process.env.X || def`: unset, empty, zero or not a number give the default.
func num(name string, def float64) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(name)), 64)
	if err != nil || f == 0 || f != f {
		return def
	}
	return f
}

func str(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// Load reads the environment.
func Load() {
	Port = int(num("PORT", 8080))
	Host = str("HOST", "0.0.0.0")
	DataDir, _ = filepath.Abs(str("DATA_DIR", "data"))
	UploadDir = filepath.Join(DataDir, "uploads")
	ClientIPHeader = strings.ToLower(os.Getenv("CLIENT_IP_HEADER"))
	WorkspaceName = str("WORKSPACE_NAME", "Main")
	MaxUploadMB = num("MAX_UPLOAD_MB", 200)
	TrashDays = num("TRASH_DAYS", 30)
	RemoteMaxMB = num("REMOTE_MAX_MB", 60)
	RemoteAllowLAN = os.Getenv("REMOTE_ALLOW_LAN") == "1"
	FolderWaitMs = num("FOLDER_WAIT_MS", 25e3)
	PushSubject = os.Getenv("PUSH_SUBJECT")
	DevicesOff = strings.EqualFold(strings.TrimSpace(os.Getenv("DEVICES")), "off")
	AppRoot = findRoot()
}

func findRoot() string {
	if r := os.Getenv("ORGANIZER_ROOT"); r != "" {
		abs, _ := filepath.Abs(r)
		return abs
	}
	var starts []string
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		starts = append(starts, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		starts = append(starts, wd)
	}
	for _, s := range starts {
		for d := s; ; d = filepath.Dir(d) {
			if st, err := os.Stat(filepath.Join(d, "public", "index.html")); err == nil && !st.IsDir() {
				return d
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	wd, _ := os.Getwd()
	return wd
}

func init() { Load() }
