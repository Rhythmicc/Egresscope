package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// Label is the macOS LaunchDaemon identifier for privileged Service Mode.
	Label = "com.egresscope.daemon"
	// PlistPath is the system LaunchDaemon descriptor location.
	PlistPath = "/Library/LaunchDaemons/com.egresscope.daemon.plist"
	// SupportDir stores root-owned binaries used by the LaunchDaemon.
	SupportDir = "/Library/Application Support/Egresscope"
	// InstalledDaemonBin is the installed path of egresscoped for Service Mode.
	InstalledDaemonBin = "/Library/Application Support/Egresscope/egresscoped"
	// InstalledCoreDir holds the root-owned mihomo binary and geoip database for Service Mode.
	InstalledCoreDir = "/Library/Application Support/Egresscope/core"
	// TrustedKeysPath holds the root-owned Ed25519 public key(s) trusted for passwordless self-upgrade.
	TrustedKeysPath = "/Library/Application Support/Egresscope/trusted_keys.pub"
	// LogOutPath is the LaunchDaemon stdout log file.
	LogOutPath = "/Library/Logs/egresscope-daemon.log"
	// LogErrPath is the LaunchDaemon stderr log file.
	LogErrPath = "/Library/Logs/egresscope-daemon.err.log"
)

// Status describes Service Mode installation and privilege status.
type Status struct {
	Installed   bool   `json:"installed"`
	Loaded      bool   `json:"loaded"`
	Privileged  bool   `json:"privileged"`
	RunningMode string `json:"runningMode"`
	Label       string `json:"label"`
	PlistPath   string `json:"plistPath"`
}

// InstallParams supplies paths and ownership for generating the LaunchDaemon plist and install script.
type InstallParams struct {
	AppDaemonBin  string `json:"appDaemonBin"`
	AppCoreDir    string `json:"appCoreDir"`
	AppPubKeyPath string `json:"appPubKeyPath,omitempty"`
	DataDir       string `json:"dataDir"`
	OwnerUID      int    `json:"ownerUid"`
	OwnerGID      int    `json:"ownerGid"`
	IPCPort       int    `json:"ipcPort"`
}

// CommandRunner abstracts `launchctl` execution for tests.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// InspectStatus checks whether the LaunchDaemon plist exists and is loaded by launchd.
func InspectStatus(ctx context.Context, runningMode string) Status {
	return InspectStatusWith(ctx, runningMode, PlistPath, execRunner{})
}

// InspectStatusWith allows custom plistPath and runner for testing.
func InspectStatusWith(ctx context.Context, runningMode, plistPath string, runner CommandRunner) Status {
	if runner == nil {
		runner = execRunner{}
	}
	_, err := os.Stat(plistPath)
	installed := err == nil

	loaded := false
	if _, lerr := runner.Run(ctx, "launchctl", "print", "system/"+Label); lerr == nil {
		loaded = true
	}

	return Status{
		Installed:   installed,
		Loaded:      loaded,
		Privileged:  os.Geteuid() == 0,
		RunningMode: runningMode,
		Label:       Label,
		PlistPath:   plistPath,
	}
}

// ValidateInstallParams ensures required paths and IDs are valid before building scripts.
func ValidateInstallParams(p InstallParams) error {
	if strings.TrimSpace(p.AppDaemonBin) == "" || !filepath.IsAbs(p.AppDaemonBin) {
		return errors.New("appDaemonBin must be an absolute path")
	}
	if strings.TrimSpace(p.AppCoreDir) == "" || !filepath.IsAbs(p.AppCoreDir) {
		return errors.New("appCoreDir must be an absolute path")
	}
	if strings.TrimSpace(p.DataDir) == "" || !filepath.IsAbs(p.DataDir) {
		return errors.New("dataDir must be an absolute path")
	}
	if p.OwnerUID < 0 || p.OwnerGID < 0 {
		return errors.New("ownerUid and ownerGid must be non-negative")
	}
	if p.IPCPort <= 0 || p.IPCPort > 65535 {
		p.IPCPort = 19098
	}
	return nil
}

// BuildPlist renders the XML property list for `/Library/LaunchDaemons/com.egresscope.daemon.plist`.
func BuildPlist(p InstallParams) (string, error) {
	if err := ValidateInstallParams(p); err != nil {
		return "", err
	}
	ipcPort := p.IPCPort
	if ipcPort <= 0 || ipcPort > 65535 {
		ipcPort = 19098
	}

	args := []string{
		InstalledDaemonBin,
		"-mode", "service",
		"-data-dir", p.DataDir,
		"-owner-uid", strconv.Itoa(p.OwnerUID),
		"-owner-gid", strconv.Itoa(p.OwnerGID),
		"-core-dir", InstalledCoreDir,
		"-ipc-port", strconv.Itoa(ipcPort),
	}

	var argXML strings.Builder
	for _, a := range args {
		argXML.WriteString("        <string>")
		argXML.WriteString(xmlEscape(a))
		argXML.WriteString("</string>\n")
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
%s    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <dict>
        <key>SuccessfulExit</key>
        <false/>
    </dict>
    <key>StandardOutPath</key>
    <string>%s</string>
    <key>StandardErrorPath</key>
    <string>%s</string>
</dict>
</plist>
`, xmlEscape(Label), argXML.String(), xmlEscape(LogOutPath), xmlEscape(LogErrPath)), nil
}

// BuildInstallScript returns an idempotent shell script meant to execute with root privileges
// (e.g. via macOS `NSAppleScript` `do shell script ... with administrator privileges`).
func BuildInstallScript(p InstallParams) (string, error) {
	plistContent, err := BuildPlist(p)
	if err != nil {
		return "", err
	}
	pubKeySrc := strings.TrimSpace(p.AppPubKeyPath)
	if pubKeySrc == "" {
		pubKeySrc = filepath.Join(filepath.Dir(p.AppCoreDir), "egresscoped.pub")
	}
	lines := []string{
		"set -e",
		fmt.Sprintf("launchctl bootout system/%s >/dev/null 2>&1 || true", Label),
		fmt.Sprintf("mkdir -p %s %s", shellQuote(SupportDir), shellQuote(InstalledCoreDir)),
		fmt.Sprintf("chown root:wheel %s %s", shellQuote(SupportDir), shellQuote(InstalledCoreDir)),
		fmt.Sprintf("chmod 0755 %s %s", shellQuote(SupportDir), shellQuote(InstalledCoreDir)),
		fmt.Sprintf("install -m 0755 -o root -g wheel %s %s", shellQuote(p.AppDaemonBin), shellQuote(InstalledDaemonBin)),
		fmt.Sprintf("if [ -f %s ]; then install -m 0600 -o root -g wheel %s %s; fi", shellQuote(pubKeySrc), shellQuote(pubKeySrc), shellQuote(TrustedKeysPath)),
		fmt.Sprintf("if [ -f %s ]; then install -m 0755 -o root -g wheel %s %s; fi", shellQuote(filepath.Join(p.AppCoreDir, "mihomo")), shellQuote(filepath.Join(p.AppCoreDir, "mihomo")), shellQuote(filepath.Join(InstalledCoreDir, "mihomo"))),
		fmt.Sprintf("if [ -f %s ]; then install -m 0644 -o root -g wheel %s %s; fi", shellQuote(filepath.Join(p.AppCoreDir, "geoip.metadb")), shellQuote(filepath.Join(p.AppCoreDir, "geoip.metadb")), shellQuote(filepath.Join(InstalledCoreDir, "geoip.metadb"))),
		fmt.Sprintf("cat <<'EGRESSCOPE_PLIST_EOF' > %s\n%sEGRESSCOPE_PLIST_EOF", shellQuote(PlistPath), plistContent),
		fmt.Sprintf("chown root:wheel %s", shellQuote(PlistPath)),
		fmt.Sprintf("chmod 0644 %s", shellQuote(PlistPath)),
		fmt.Sprintf("launchctl bootstrap system %s", shellQuote(PlistPath)),
		fmt.Sprintf("launchctl kickstart -k system/%s >/dev/null 2>&1 || true", Label),
	}
	return strings.Join(lines, "\n"), nil
}

// BuildUninstallScript returns a root shell script that unloads and removes the LaunchDaemon.
func BuildUninstallScript() string {
	lines := []string{
		"set -e",
		fmt.Sprintf("launchctl bootout system/%s >/dev/null 2>&1 || true", Label),
		fmt.Sprintf("rm -f %s", shellQuote(PlistPath)),
		fmt.Sprintf("rm -rf %s", shellQuote(SupportDir)),
	}
	return strings.Join(lines, "\n")
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
