// Package app coordinates profile persistence, downloads, and service operations.
package app

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/easytier/easytier-tui/internal/config"
	"github.com/easytier/easytier-tui/internal/easytier"
	"github.com/easytier/easytier-tui/internal/service"
)

// Controller provides application operations independently of the user interface.
type Controller struct {
	Store   *config.Store
	Manager service.Manager
}

// New initializes and validates the default store and selects a service backend.
func New() (*Controller, error) {
	store, err := config.DefaultStore()
	if err != nil {
		return nil, fmt.Errorf("initialize application store: %w", err)
	}
	if err := store.EnsureDirs(); err != nil {
		return nil, fmt.Errorf("initialize application directories: %w", err)
	}
	controller := &Controller{Store: store}
	if _, err := controller.Profiles(); err != nil {
		return nil, err
	}
	controller.Manager = service.NewAutoManager(store)
	return controller, nil
}

// Profiles loads and validates the saved profiles without caching them.
func (c *Controller) Profiles() ([]config.Profile, error) {
	profiles, err := c.Store.Load()
	if err != nil {
		return nil, fmt.Errorf("load profiles: %w", err)
	}
	seen := make(map[string]bool, len(profiles))
	for _, profile := range profiles {
		if err := config.Validate(profile); err != nil {
			return nil, fmt.Errorf("validate saved profile %q: %w", profile.Name, err)
		}
		if seen[profile.Name] {
			return nil, fmt.Errorf("duplicate saved profile %q", profile.Name)
		}
		seen[profile.Name] = true
	}
	return profiles, nil
}

// Version returns the installed release tag, or an empty string if unavailable.
func (c *Controller) Version() string {
	data, err := os.ReadFile(filepath.Join(c.Store.Root, "version"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// Save persists a validated profile. Creation never overwrites an existing name.
// Updating uses the store's upsert semantics and conflict checks.
func (c *Controller) Save(profile config.Profile, creating bool) error {
	if err := config.Validate(profile); err != nil {
		return fmt.Errorf("save profile %q: %w", profile.Name, err)
	}
	if creating {
		profiles, err := c.Profiles()
		if err != nil {
			return fmt.Errorf("create profile %q: %w", profile.Name, err)
		}
		for _, existing := range profiles {
			if existing.Name == profile.Name {
				return fmt.Errorf("create profile %q: already exists", profile.Name)
			}
		}
	}
	if err := c.Store.Upsert(profile); err != nil {
		return fmt.Errorf("save profile %q: %w", profile.Name, err)
	}
	return nil
}

// CopyDraft copies connection settings without reusing instance-specific identity.
// Slice fields are independent of source, so editing the draft cannot change it.
func (c *Controller) CopyDraft(source config.Profile) config.Profile {
	draft := source
	draft.Name = ""
	draft.IPv4 = ""
	draft.DevName = ""
	draft.InstanceName = ""
	draft.Listeners = nil
	draft.CreatedAt = ""
	draft.UpdatedAt = ""
	draft.Peers = append([]string(nil), source.Peers...)
	draft.ExtraArgs = append([]string(nil), source.ExtraArgs...)
	return draft
}

// Delete removes a stopped profile, first uninstalling its service if installed.
// Status and uninstall failures leave the saved profile intact.
func (c *Controller) Delete(profile config.Profile) error {
	if err := config.Validate(profile); err != nil {
		return fmt.Errorf("delete profile %q: %w", profile.Name, err)
	}
	status, err := c.Manager.Status(profile.ServiceName())
	if err != nil {
		return fmt.Errorf("delete profile %q: check service status: %w", profile.Name, err)
	}
	if status.Running {
		return fmt.Errorf("delete profile %q: service is running; stop it first", profile.Name)
	}
	if status.Installed {
		if err := c.Manager.Uninstall(profile.ServiceName()); err != nil {
			return fmt.Errorf("delete profile %q: uninstall service: %w", profile.Name, err)
		}
	}
	if err := c.Store.Delete(profile.Name); err != nil {
		return fmt.Errorf("delete profile %q: %w", profile.Name, err)
	}
	return nil
}

// Execute validates the profile and dispatches a service action to the backend.
// Supported actions are install, uninstall, start, stop, restart, enable, disable.
func (c *Controller) Execute(action string, profile config.Profile) error {
	if err := config.Validate(profile); err != nil {
		return fmt.Errorf("%s service for profile %q: %w", action, profile.Name, err)
	}
	var err error
	switch action {
	case "install":
		err = c.Manager.Install(profile, c.Store.BinaryPath)
	case "uninstall":
		err = c.Manager.Uninstall(profile.ServiceName())
	case "start":
		err = c.Manager.Start(profile, c.Store.BinaryPath)
	case "stop":
		err = c.Manager.Stop(profile.ServiceName())
	case "restart":
		err = c.Manager.Restart(profile, c.Store.BinaryPath)
	case "enable":
		err = c.Manager.Enable(profile.ServiceName())
	case "disable":
		err = c.Manager.Disable(profile.ServiceName())
	default:
		return fmt.Errorf("unknown service action %q for profile %q", action, profile.Name)
	}
	if err != nil {
		return fmt.Errorf("%s service for profile %q: %w", action, profile.Name, err)
	}
	return nil
}

// Download installs the latest compatible EasyTier release and returns its tag.
// The caller must obtain confirmation first. Running services are not restarted.
func (c *Controller) Download() (string, error) {
	downloader := &easytier.Downloader{Store: c.Store, Client: &http.Client{Timeout: 5 * time.Minute}}
	tag, asset, err := downloader.Latest()
	if err != nil {
		return "", fmt.Errorf("find latest EasyTier release: %w", err)
	}
	if err := downloader.Install(tag, asset); err != nil {
		return "", fmt.Errorf("install EasyTier %q: %w", tag, err)
	}
	return tag, nil
}
