package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// Profile contains the EasyTier options for one independently managed instance.
type Profile struct {
	Name          string   `json:"name"`
	NetworkName   string   `json:"network_name,omitempty"`
	NetworkSecret string   `json:"network_secret,omitempty"`
	IPv4          string   `json:"ipv4,omitempty"`
	DHCP          bool     `json:"dhcp,omitempty"`
	Hostname      string   `json:"hostname,omitempty"`
	InstanceName  string   `json:"instance_name,omitempty"`
	DevName       string   `json:"dev_name,omitempty"`
	MTU           string   `json:"mtu,omitempty"`
	Listeners     []string `json:"listeners,omitempty"`
	Peers         []string `json:"peers,omitempty"`
	ExtraArgs     []string `json:"extra_args,omitempty"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

// Store persists profiles and service metadata under one application directory.
type Store struct {
	Root         string
	ProfilesFile string
	BinaryPath   string
	LogsDir      string
	ServicesDir  string
}

func NewStore(root string) *Store {
	binaryName := "easytier-core"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	return &Store{
		Root:         root,
		ProfilesFile: filepath.Join(root, "profiles.json"),
		BinaryPath:   filepath.Join(root, "bin", binaryName),
		LogsDir:      filepath.Join(root, "logs"),
		ServicesDir:  filepath.Join(root, "services"),
	}
}

// DefaultStore returns the per-user application store.
func DefaultStore() (*Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home directory: %w", err)
	}
	return NewStore(filepath.Join(home, ".config", "easytier-tui")), nil
}

func (s *Store) EnsureDirs() error {
	for _, dir := range []string{s.Root, filepath.Dir(s.BinaryPath), s.LogsDir, s.ServicesDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	return nil
}

// Load returns all saved profiles. A missing profile file is treated as empty state.
func (s *Store) Load() ([]Profile, error) {
	data, err := os.ReadFile(s.ProfilesFile)
	if errors.Is(err, os.ErrNotExist) {
		return []Profile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read profiles: %w", err)
	}
	var profiles []Profile
	if err := json.Unmarshal(data, &profiles); err != nil {
		return nil, fmt.Errorf("decode profiles: %w", err)
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Name < profiles[j].Name })
	return profiles, nil
}

func (s *Store) Save(profiles []Profile) error {
	if err := s.EnsureDirs(); err != nil {
		return err
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Name < profiles[j].Name })
	data, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil {
		return fmt.Errorf("encode profiles: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(s.Root, "profiles-*.json")
	if err != nil {
		return fmt.Errorf("create profile temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("protect profile temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write profiles: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close profiles: %w", err)
	}
	if err := os.Rename(tmpName, s.ProfilesFile); err != nil {
		return fmt.Errorf("replace profiles: %w", err)
	}
	return nil
}

func (s *Store) Upsert(profile Profile) error {
	if err := Validate(profile); err != nil {
		return err
	}
	profiles, err := s.Load()
	if err != nil {
		return err
	}
	for _, other := range profiles {
		if other.Name == profile.Name {
			continue
		}
		if !profile.DHCP && !other.DHCP && profile.IPv4 != "" && profile.IPv4 == other.IPv4 {
			return fmt.Errorf("IPv4 %q is already used by profile %q", profile.IPv4, other.Name)
		}
		if profile.DevName != "" && profile.DevName == other.DevName {
			return fmt.Errorf("virtual device %q is already used by profile %q", profile.DevName, other.Name)
		}
		for _, listener := range profile.Listeners {
			for _, otherListener := range other.Listeners {
				if strings.EqualFold(strings.TrimSpace(listener), strings.TrimSpace(otherListener)) {
					return fmt.Errorf("listener %q is already used by profile %q", listener, other.Name)
				}
			}
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for i := range profiles {
		if profiles[i].Name == profile.Name {
			profile.CreatedAt = profiles[i].CreatedAt
			if profile.CreatedAt == "" {
				profile.CreatedAt = now
			}
			profile.UpdatedAt = now
			profiles[i] = profile
			return s.Save(profiles)
		}
	}
	profile.CreatedAt = now
	profile.UpdatedAt = now
	profiles = append(profiles, profile)
	return s.Save(profiles)
}

func (s *Store) Delete(name string) error {
	profiles, err := s.Load()
	if err != nil {
		return err
	}
	result := profiles[:0]
	found := false
	for _, profile := range profiles {
		if profile.Name == name {
			found = true
			continue
		}
		result = append(result, profile)
	}
	if !found {
		return fmt.Errorf("profile %q does not exist", name)
	}
	return s.Save(result)
}

func Validate(profile Profile) error {
	if strings.TrimSpace(profile.Name) != profile.Name || !validName.MatchString(profile.Name) {
		return fmt.Errorf("profile name must contain 1-64 letters, numbers, _, ., or - and start with a letter or number")
	}
	for _, value := range append(append(profile.Listeners, profile.Peers...), profile.ExtraArgs...) {
		if strings.ContainsAny(value, "\r\n") {
			return errors.New("profile arguments cannot contain newlines")
		}
	}
	return nil
}

func (p Profile) ServiceName() string { return "easytier-tui-" + p.Name }

func (p Profile) ConfigDir(root string) string { return filepath.Join(root, "profiles", p.Name) }
