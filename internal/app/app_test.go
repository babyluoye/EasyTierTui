package app

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/easytier/easytier-tui/internal/config"
	"github.com/easytier/easytier-tui/internal/service"
)

type managerCall struct {
	action  string
	name    string
	profile config.Profile
	binary  string
}

type fakeManager struct {
	calls     []managerCall
	status    service.Status
	statusErr error
	actionErr error
}

var _ service.Manager = (*fakeManager)(nil)

func (m *fakeManager) record(action, name string, profile config.Profile, binary string) error {
	m.calls = append(m.calls, managerCall{action: action, name: name, profile: profile, binary: binary})
	return m.actionErr
}

func (m *fakeManager) Install(p config.Profile, binary string) error {
	return m.record("install", p.ServiceName(), p, binary)
}
func (m *fakeManager) Uninstall(name string) error {
	return m.record("uninstall", name, config.Profile{}, "")
}
func (m *fakeManager) Start(p config.Profile, binary string) error {
	return m.record("start", p.ServiceName(), p, binary)
}
func (m *fakeManager) Stop(name string) error {
	return m.record("stop", name, config.Profile{}, "")
}
func (m *fakeManager) Restart(p config.Profile, binary string) error {
	return m.record("restart", p.ServiceName(), p, binary)
}
func (m *fakeManager) Enable(name string) error {
	return m.record("enable", name, config.Profile{}, "")
}
func (m *fakeManager) Disable(name string) error {
	return m.record("disable", name, config.Profile{}, "")
}
func (m *fakeManager) Status(name string) (service.Status, error) {
	m.calls = append(m.calls, managerCall{action: "status", name: name})
	return m.status, m.statusErr
}
func (m *fakeManager) Logs(string, int) (string, error) { return "", nil }
func (m *fakeManager) Backend() string                  { return "fake" }

func testController(t *testing.T) (*Controller, *fakeManager) {
	t.Helper()
	store := config.NewStore(t.TempDir())
	if err := store.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	manager := &fakeManager{}
	return &Controller{Store: store, Manager: manager}, manager
}

func TestSaveDuplicateProtectionAndUpdate(t *testing.T) {
	controller, _ := testController(t)
	original := config.Profile{Name: "home", NetworkName: "original", NetworkSecret: "secret"}
	if err := controller.Save(original, true); err != nil {
		t.Fatal(err)
	}
	before, err := controller.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	changed := original
	changed.NetworkName = "replacement"
	if err := controller.Save(changed, true); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate creation error = %v", err)
	}
	after, err := controller.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("duplicate creation changed saved profiles: %#v", after)
	}
	if err := controller.Save(changed, false); err != nil {
		t.Fatal(err)
	}
	after, err = controller.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 1 || after[0].NetworkName != "replacement" || after[0].CreatedAt != before[0].CreatedAt {
		t.Fatalf("update did not preserve identity and creation time: %#v", after)
	}
	if err := controller.Save(config.Profile{Name: "new-upsert"}, false); err != nil {
		t.Fatalf("upsert of missing profile: %v", err)
	}
}

func TestSaveValidationAndConflicts(t *testing.T) {
	controller, manager := testController(t)
	original := config.Profile{
		Name: "original", IPv4: "10.0.0.1", DevName: "tun-original",
		Listeners: []string{"tcp://0.0.0.0:11010"},
	}
	if err := controller.Save(original, true); err != nil {
		t.Fatal(err)
	}
	for name, profile := range map[string]config.Profile{
		"invalid name": {Name: "../escape"},
		"newline":      {Name: "copy", Peers: []string{"peer\nargument"}},
		"ip":           {Name: "copy", IPv4: original.IPv4},
		"device":       {Name: "copy", DevName: original.DevName},
		"listener":     {Name: "copy", Listeners: append([]string(nil), original.Listeners...)},
	} {
		t.Run(name, func(t *testing.T) {
			if err := controller.Save(profile, true); err == nil {
				t.Fatal("expected validation or conflict error")
			}
		})
	}
	profiles, err := controller.Profiles()
	if err != nil || len(profiles) != 1 {
		t.Fatalf("failed saves changed store: profiles=%#v, err=%v", profiles, err)
	}
	if len(manager.calls) != 0 {
		t.Fatalf("save unexpectedly operated on services: %#v", manager.calls)
	}
}

func TestCopyDraft(t *testing.T) {
	controller, _ := testController(t)
	source := config.Profile{
		Name: "source", NetworkName: "network", NetworkSecret: "secret",
		IPv4: "10.1.0.1", Hostname: "host", InstanceName: "instance", DevName: "tun-source", MTU: "1400",
		Listeners: []string{"tcp://0.0.0.0:11010"}, Peers: []string{"tcp://peer:11010"},
		ExtraArgs: []string{"--no-tun"}, CreatedAt: "old-created", UpdatedAt: "old-updated",
	}
	if err := controller.Save(source, true); err != nil {
		t.Fatal(err)
	}
	before, err := controller.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	draft := controller.CopyDraft(source)
	want := source
	want.Name, want.IPv4, want.DevName, want.InstanceName = "", "", "", ""
	want.Listeners = nil
	want.CreatedAt, want.UpdatedAt = "", ""
	if !reflect.DeepEqual(draft, want) {
		t.Fatalf("draft = %#v, want %#v", draft, want)
	}
	if err := controller.Save(draft, true); err == nil {
		t.Fatal("unnamed draft should not be saved")
	}
	draft.Name = source.Name
	if err := controller.Save(draft, true); err == nil {
		t.Fatal("copy must not overwrite its source")
	}
	draft.Peers[0] = "tcp://another-peer:11010"
	draft.ExtraArgs[0] = "--multi-thread"
	if source.Peers[0] != "tcp://peer:11010" || source.ExtraArgs[0] != "--no-tun" {
		t.Fatal("editing draft slices mutated source")
	}
	draft.Name = "copy"
	if err := controller.Save(draft, true); err != nil {
		t.Fatalf("copy retained conflicting identity: %v", err)
	}
	profiles, err := controller.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 2 || !reflect.DeepEqual(profiles[1], before[0]) {
		t.Fatalf("copy changed source: %#v", profiles)
	}
	if profiles[0].ServiceName() == profiles[1].ServiceName() || profiles[0].ConfigDir(controller.Store.Root) == profiles[1].ConfigDir(controller.Store.Root) {
		t.Fatal("copy shares a service or configuration directory with source")
	}
	if profiles[0].CreatedAt == "" || profiles[0].UpdatedAt == "" {
		t.Fatal("saved copy has no fresh timestamps")
	}
}

func TestDelete(t *testing.T) {
	backendErr := errors.New("backend failure")
	for _, tt := range []struct {
		name      string
		status    service.Status
		statusErr error
		actionErr error
		wantCalls []string
		wantError bool
	}{
		{name: "running", status: service.Status{Installed: true, Running: true}, wantCalls: []string{"status"}, wantError: true},
		{name: "running without installation", status: service.Status{Running: true}, wantCalls: []string{"status"}, wantError: true},
		{name: "status error", statusErr: backendErr, wantCalls: []string{"status"}, wantError: true},
		{name: "status error with installation", status: service.Status{Installed: true}, statusErr: backendErr, wantCalls: []string{"status"}, wantError: true},
		{name: "uninstall error", status: service.Status{Installed: true}, actionErr: backendErr, wantCalls: []string{"status", "uninstall"}, wantError: true},
		{name: "installed stopped", status: service.Status{Installed: true}, wantCalls: []string{"status", "uninstall"}},
		{name: "not installed", wantCalls: []string{"status"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			controller, manager := testController(t)
			profile := config.Profile{Name: "home"}
			if err := controller.Save(profile, true); err != nil {
				t.Fatal(err)
			}
			manager.status, manager.statusErr, manager.actionErr = tt.status, tt.statusErr, tt.actionErr
			err := controller.Delete(profile)
			if (err != nil) != tt.wantError {
				t.Fatalf("Delete error = %v, want error %v", err, tt.wantError)
			}
			if (tt.statusErr != nil || tt.actionErr != nil) && !errors.Is(err, backendErr) {
				t.Fatalf("Delete lost underlying error: %v", err)
			}
			if err != nil && !strings.Contains(err.Error(), profile.Name) {
				t.Fatalf("Delete error lacks profile context: %v", err)
			}
			var actions []string
			for _, call := range manager.calls {
				actions = append(actions, call.action)
				if call.name != profile.ServiceName() {
					t.Fatalf("incorrect service name: %q", call.name)
				}
			}
			if !reflect.DeepEqual(actions, tt.wantCalls) {
				t.Fatalf("calls = %v, want %v", actions, tt.wantCalls)
			}
			profiles, loadErr := controller.Profiles()
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			if (len(profiles) == 1) != tt.wantError {
				t.Fatalf("unexpected profiles remaining: %#v", profiles)
			}
		})
	}
}

func TestExecuteDispatch(t *testing.T) {
	for _, action := range []string{"install", "uninstall", "start", "stop", "restart", "enable", "disable"} {
		t.Run(action, func(t *testing.T) {
			controller, manager := testController(t)
			profile := config.Profile{Name: "home", NetworkName: "network", Peers: []string{"tcp://peer:11010"}}
			want := managerCall{action: action, name: profile.ServiceName()}
			if action == "install" || action == "start" || action == "restart" {
				want.profile, want.binary = profile, controller.Store.BinaryPath
			}
			if err := controller.Execute(action, profile); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(manager.calls, []managerCall{want}) {
				t.Fatalf("calls = %#v, want %#v", manager.calls, want)
			}
			manager.calls = nil
			manager.actionErr = errors.New("backend failure")
			err := controller.Execute(action, profile)
			if !errors.Is(err, manager.actionErr) || !strings.Contains(err.Error(), action) || !strings.Contains(err.Error(), profile.Name) {
				t.Fatalf("missing action/profile/cause in error: %v", err)
			}
		})
	}
}

func TestServiceOperationsRejectInvalidProfiles(t *testing.T) {
	for _, action := range []string{"install", "uninstall", "start", "stop", "restart", "enable", "disable", "delete"} {
		t.Run(action, func(t *testing.T) {
			controller, manager := testController(t)
			for _, profile := range []config.Profile{
				{Name: "../escape"},
				{Name: "valid-name", ExtraArgs: []string{"--argument\ninjection"}},
			} {
				var err error
				if action == "delete" {
					err = controller.Delete(profile)
				} else {
					err = controller.Execute(action, profile)
				}
				if err == nil || len(manager.calls) != 0 {
					t.Fatalf("invalid profile reached backend: err=%v, calls=%#v", err, manager.calls)
				}
			}
		})
	}
	controller, manager := testController(t)
	if err := controller.Execute("unknown", config.Profile{Name: "home"}); err == nil || len(manager.calls) != 0 {
		t.Fatalf("unknown action: err=%v, calls=%#v", err, manager.calls)
	}
}

func TestProfilesAndVersion(t *testing.T) {
	controller, _ := testController(t)
	profiles, err := controller.Profiles()
	if err != nil || len(profiles) != 0 {
		t.Fatalf("empty store: profiles=%#v, err=%v", profiles, err)
	}
	if got := controller.Version(); got != "" {
		t.Fatalf("missing version = %q", got)
	}
	if err := os.WriteFile(filepath.Join(controller.Store.Root, "version"), []byte(" v2.3.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := controller.Version(); got != "v2.3.4" {
		t.Fatalf("version = %q", got)
	}
	for _, data := range []string{
		"not json", `[{"name":"../invalid"}]`, `[{"name":"same"},{"name":"same"}]`,
	} {
		if err := os.WriteFile(controller.Store.ProfilesFile, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := controller.Profiles(); err == nil {
			t.Fatalf("accepted invalid saved profiles: %s", data)
		}
		if err := controller.Save(config.Profile{Name: "new"}, true); err == nil {
			t.Fatalf("creation ignored invalid saved profiles: %s", data)
		}
	}
}

func TestNew(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// Keep constructor tests independent of the host's systemd installation.
	t.Setenv("PATH", t.TempDir())
	controller, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if controller.Manager == nil {
		t.Fatal("New did not initialize a manager")
	}
	for _, dir := range []string{controller.Store.Root, filepath.Dir(controller.Store.BinaryPath), controller.Store.LogsDir, controller.Store.ServicesDir} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("missing directory %q: %v", dir, err)
		}
	}
	if err := os.WriteFile(controller.Store.ProfilesFile, []byte(`[{"name":"../invalid"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(); err == nil {
		t.Fatal("New accepted invalid saved profiles")
	}
	if err := os.WriteFile(controller.Store.ProfilesFile, []byte("invalid json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(); err == nil {
		t.Fatal("New accepted corrupt store")
	}
}
