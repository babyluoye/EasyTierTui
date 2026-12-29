package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/easytier/easytier-tui/internal/config"
)

// Status describes one managed EasyTier instance.
type Status struct {
	Installed bool
	Enabled   bool
	Running   bool
	PID       int
	Detail    string
}

// Manager abstracts a system service backend.
type Manager interface {
	Install(config.Profile, string) error
	Uninstall(string) error
	Start(config.Profile, string) error
	Stop(string) error
	Restart(config.Profile, string) error
	Enable(string) error
	Disable(string) error
	Status(string) (Status, error)
	Logs(string, int) (string, error)
	Backend() string
}

// NewAutoManager uses a per-user systemd service when available and falls back to managed processes.
func NewAutoManager(store *config.Store) Manager {
	if runtime.GOOS == "linux" {
		if systemctl, err := exec.LookPath("systemctl"); err == nil {
			if err := exec.Command(systemctl, "--user", "show-environment").Run(); err == nil {
				return &systemdManager{store: store, systemctl: systemctl}
			}
		}
	}
	return &processManager{store: store}
}

func easyTierArgs(profile config.Profile) []string {
	args := make([]string, 0, 8+len(profile.Listeners)+len(profile.Peers)+len(profile.ExtraArgs))
	if profile.NetworkName != "" {
		args = append(args, "--network-name", profile.NetworkName)
	}
	if profile.NetworkSecret != "" {
		args = append(args, "--network-secret", profile.NetworkSecret)
	}
	if profile.DHCP {
		args = append(args, "--dhcp")
	} else if profile.IPv4 != "" {
		args = append(args, "--ipv4", profile.IPv4)
	}
	if profile.Hostname != "" {
		args = append(args, "--hostname", profile.Hostname)
	}
	if profile.InstanceName != "" {
		args = append(args, "--instance-name", profile.InstanceName)
	}
	if profile.DevName != "" {
		args = append(args, "--dev-name", profile.DevName)
	}
	if profile.MTU != "" {
		args = append(args, "--mtu", profile.MTU)
	}
	if len(profile.Listeners) > 0 {
		args = append(args, "--listeners")
		args = append(args, profile.Listeners...)
	}
	if len(profile.Peers) > 0 {
		args = append(args, "--peers")
		args = append(args, profile.Peers...)
	}
	return append(args, profile.ExtraArgs...)
}

func serviceArgs(binary string, profile config.Profile) []string {
	return append([]string{binary}, easyTierArgs(profile)...)
}

type systemdManager struct {
	store     *config.Store
	systemctl string
}

func (m *systemdManager) Backend() string { return "systemd --user" }
func (m *systemdManager) unitPath(name string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "systemd", "user", name+".service")
}
func (m *systemdManager) run(args ...string) error {
	cmd := exec.Command(m.systemctl, append([]string{"--user"}, args...)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}
func (m *systemdManager) Install(profile config.Profile, binary string) error {
	if binary == "" {
		return errors.New("EasyTier binary is not installed")
	}
	if _, err := os.Stat(binary); err != nil {
		return fmt.Errorf("EasyTier binary %q is unavailable: %w", binary, err)
	}
	if err := os.MkdirAll(filepath.Dir(m.unitPath(profile.ServiceName())), 0o755); err != nil {
		return err
	}
	configDir := profile.ConfigDir(m.store.Root)
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return err
	}
	parts := make([]string, 0, len(serviceArgs(binary, profile)))
	for _, arg := range serviceArgs(binary, profile) {
		parts = append(parts, systemdQuote(arg))
	}
	unit := strings.Join([]string{
		"[Unit]", "Description=EasyTier instance " + profile.Name, "After=network-online.target", "Wants=network-online.target", "",
		"[Service]", "Type=simple", "ExecStart=" + strings.Join(parts, " "), "WorkingDirectory=" + systemdEscapePath(configDir), "Restart=on-failure", "RestartSec=3", "",
		"[Install]", "WantedBy=default.target", "",
	}, "\n")
	if err := os.WriteFile(m.unitPath(profile.ServiceName()), []byte(unit), 0o600); err != nil {
		return fmt.Errorf("write service unit: %w", err)
	}
	return m.run("daemon-reload")
}
func (m *systemdManager) Uninstall(name string) error {
	_ = m.run("disable", name)
	_ = m.run("stop", name)
	if err := os.Remove(m.unitPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return m.run("daemon-reload")
}
func (m *systemdManager) Start(profile config.Profile, binary string) error {
	if err := m.Install(profile, binary); err != nil {
		return err
	}
	return m.run("start", profile.ServiceName())
}
func (m *systemdManager) Stop(name string) error { return m.run("stop", name) }
func (m *systemdManager) Restart(profile config.Profile, binary string) error {
	if err := m.Install(profile, binary); err != nil {
		return err
	}
	return m.run("restart", profile.ServiceName())
}
func (m *systemdManager) Enable(name string) error  { return m.run("enable", name) }
func (m *systemdManager) Disable(name string) error { return m.run("disable", name) }
func (m *systemdManager) Status(name string) (Status, error) {
	status := Status{Installed: fileExists(m.unitPath(name))}
	if !status.Installed {
		return status, nil
	}
	active := exec.Command(m.systemctl, "--user", "is-active", name).Run() == nil
	status.Running = active
	status.Enabled = exec.Command(m.systemctl, "--user", "is-enabled", name).Run() == nil
	out, err := exec.Command(m.systemctl, "--user", "show", name, "-p", "MainPID", "--value").Output()
	if err == nil {
		status.PID, _ = strconv.Atoi(strings.TrimSpace(string(out)))
	}
	if active {
		status.Detail = "active"
	} else {
		status.Detail = "inactive"
	}
	return status, nil
}
func (m *systemdManager) Logs(name string, lines int) (string, error) {
	out, err := exec.Command("journalctl", "--user-unit", name, "-n", strconv.Itoa(lines), "--no-pager", "-o", "short-precise").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("journalctl: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func systemdEscapePath(value string) string {
	var escaped strings.Builder
	for _, r := range value {
		switch r {
		case ' ':
			escaped.WriteString("\\x20")
		case '\t':
			escaped.WriteString("\\x09")
		case '\n':
			escaped.WriteString("\\x0a")
		case '\r':
			escaped.WriteString("\\x0d")
		case '\\':
			escaped.WriteString("\\\\")
		case '%':
			escaped.WriteString("%%")
		default:
			escaped.WriteRune(r)
		}
	}
	return escaped.String()
}

func systemdQuote(value string) string {
	var escaped strings.Builder
	escaped.Grow(len(value) + 2)
	escaped.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\':
			escaped.WriteString("\\\\")
		case '"':
			escaped.WriteString("\\\"")
		case '%':
			escaped.WriteString("%%")
		case '$':
			escaped.WriteString("$$")
		case '\n', '\r':
			escaped.WriteByte(' ')
		default:
			escaped.WriteRune(r)
		}
	}
	escaped.WriteByte('"')
	return escaped.String()
}

type processDefinition struct {
	Profile config.Profile
	Binary  string
}
type processManager struct{ store *config.Store }

func (m *processManager) Backend() string { return "direct process" }
func (m *processManager) definitionPath(name string) string {
	return filepath.Join(m.store.ServicesDir, name+".json")
}
func (m *processManager) pidPath(name string) string {
	return filepath.Join(m.store.ServicesDir, name+".pid")
}
func (m *processManager) logPath(name string) string {
	return filepath.Join(m.store.LogsDir, name+".log")
}
func (m *processManager) readDefinition(name string) (processDefinition, error) {
	data, err := os.ReadFile(m.definitionPath(name))
	if err != nil {
		return processDefinition{}, err
	}
	var definition processDefinition
	if err := json.Unmarshal(data, &definition); err != nil {
		return definition, err
	}
	return definition, nil
}
func (m *processManager) Install(profile config.Profile, binary string) error {
	if binary == "" {
		return errors.New("EasyTier binary is not installed")
	}
	if _, err := os.Stat(binary); err != nil {
		return fmt.Errorf("EasyTier binary %q is unavailable: %w", binary, err)
	}
	if err := m.store.EnsureDirs(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(processDefinition{Profile: profile, Binary: binary}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.definitionPath(profile.ServiceName()), append(data, '\n'), 0o600)
}
func (m *processManager) Uninstall(name string) error {
	_ = m.Stop(name)
	if err := os.Remove(m.definitionPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_ = os.Remove(m.pidPath(name))
	return nil
}
func (m *processManager) Start(profile config.Profile, binary string) error {
	if err := m.Install(profile, binary); err != nil {
		return err
	}
	if status, _ := m.Status(profile.ServiceName()); status.Running {
		return fmt.Errorf("service %q is already running", profile.ServiceName())
	}
	if err := os.MkdirAll(m.store.LogsDir, 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(m.logPath(profile.ServiceName()), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(binary, easyTierArgs(profile)...)
	cmd.Dir = profile.ConfigDir(m.store.Root)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := os.MkdirAll(cmd.Dir, 0o755); err != nil {
		_ = logFile.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start EasyTier: %w", err)
	}
	_ = logFile.Close()
	_ = cmd.Process.Release()
	return os.WriteFile(m.pidPath(profile.ServiceName()), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600)
}
func (m *processManager) Stop(name string) error {
	pid, err := m.readPID(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		_ = os.Remove(m.pidPath(name))
		return nil
	}
	if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return os.Remove(m.pidPath(name))
}
func (m *processManager) Restart(profile config.Profile, binary string) error {
	_ = m.Stop(profile.ServiceName())
	return m.Start(profile, binary)
}
func (m *processManager) Enable(string) error {
	return errors.New("direct process backend does not support boot auto-start")
}
func (m *processManager) Disable(string) error {
	return errors.New("direct process backend does not support boot auto-start")
}
func (m *processManager) readPID(name string) (int, error) {
	data, err := os.ReadFile(m.pidPath(name))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}
func (m *processManager) Status(name string) (Status, error) {
	status := Status{Installed: fileExists(m.definitionPath(name))}
	if !status.Installed {
		return status, nil
	}
	pid, err := m.readPID(name)
	if err != nil {
		return status, nil
	}
	status.PID = pid
	process, err := os.FindProcess(pid)
	if err == nil && process.Signal(syscall.Signal(0)) == nil {
		status.Running = true
		status.Detail = "running"
	} else {
		status.Detail = "stopped"
	}
	return status, nil
}
func (m *processManager) Logs(name string, lines int) (string, error) {
	if lines <= 0 {
		return "", nil
	}
	file, err := os.Open(m.logPath(name))
	if err != nil {
		return "", err
	}
	defer file.Close()
	end, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	const chunkSize = 4096
	var data []byte
	position := end
	for position > 0 {
		size := int64(chunkSize)
		if position < size {
			size = position
		}
		position -= size
		chunk := make([]byte, size)
		if _, err := file.ReadAt(chunk, position); err != nil && err != io.EOF {
			return "", err
		}
		data = append(chunk, data...)
		if bytes.Count(data, []byte{'\n'}) > lines {
			break
		}
	}
	rows := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(rows) > lines {
		rows = rows[len(rows)-lines:]
	}
	return strings.Join(rows, "\n"), nil
}
func fileExists(path string) bool { _, err := os.Stat(path); return err == nil }
