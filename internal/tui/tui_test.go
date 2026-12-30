package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/easytier/easytier-tui/internal/app"
	"github.com/easytier/easytier-tui/internal/config"
	"github.com/easytier/easytier-tui/internal/service"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// This fake never starts processes or invokes the host's service manager. The
// poller calls Status off the event loop, so even test observations take mu.
type simulationManager struct {
	mu            sync.Mutex
	status        service.Status
	statusErr     error
	statusCalls   []string
	actions       []string
	actionStarted chan<- string
	actionRelease <-chan struct{}
}

var _ service.Manager = (*simulationManager)(nil)

func (m *simulationManager) record(action, name string) error {
	m.mu.Lock()
	m.actions = append(m.actions, action+":"+name)
	started, release := m.actionStarted, m.actionRelease
	m.mu.Unlock()
	if started != nil {
		started <- action + ":" + name
	}
	if release != nil {
		<-release
	}
	return nil
}

func (m *simulationManager) Install(p config.Profile, _ string) error {
	return m.record("install", p.ServiceName())
}
func (m *simulationManager) Uninstall(name string) error { return m.record("uninstall", name) }
func (m *simulationManager) Start(p config.Profile, _ string) error {
	return m.record("start", p.ServiceName())
}
func (m *simulationManager) Stop(name string) error { return m.record("stop", name) }
func (m *simulationManager) Restart(p config.Profile, _ string) error {
	return m.record("restart", p.ServiceName())
}
func (m *simulationManager) Enable(name string) error  { return m.record("enable", name) }
func (m *simulationManager) Disable(name string) error { return m.record("disable", name) }
func (m *simulationManager) Logs(name string, _ int) (string, error) {
	return "", m.record("logs", name)
}
func (m *simulationManager) Backend() string { return "simulation backend" }
func (m *simulationManager) Status(name string) (service.Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statusCalls = append(m.statusCalls, name)
	return m.status, m.statusErr
}
func (m *simulationManager) calls() (actions, statuses []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.actions...), append([]string(nil), m.statusCalls...)
}

type simulationFrame struct {
	screen, details, footer  string
	overlay, page, selected  string
	profileFocus             bool
	detailsFocus             bool
	actionsFocus             bool
	busy                     bool
	count, index             int
	actionCount, actionIndex int
	focus                    tview.Primitive
	detailContent            tview.Primitive
	contentFocus             bool
	draws                    int
}

type simulationMouseEvent struct {
	event  *tcell.EventMouse
	action tview.MouseAction
	draws  int
}

type runningSimulation struct {
	u          *ui
	screen     tcell.SimulationScreen
	manager    *simulationManager
	store      *config.Store
	done       chan struct{}
	mouse      chan simulationMouseEvent
	keys       chan *tcell.EventKey
	pendingKey *tcell.EventKey // Only accessed on the UI event loop.
	draws      int             // Only accessed on the UI event loop.
	runErr     error           // Written before done is closed; only read after receiving done.
}

const simulationTimeout = 5 * time.Second

func startSimulation(t *testing.T, width, height int, manager *simulationManager, profiles ...config.Profile) *runningSimulation {
	t.Helper()
	store := config.NewStore(t.TempDir())
	controller := &app.Controller{Store: store, Manager: manager}
	if err := store.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	for _, profile := range profiles {
		if err := controller.Save(profile, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(store.Root, "version"), []byte("v-test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u, err := newUI(controller)
	if err != nil {
		t.Fatal(err)
	}
	sim := tcell.NewSimulationScreen("UTF-8")
	u.app.SetScreen(sim) // SetScreen initializes the simulation (and resets its size).
	sim.SetSize(width, height)
	r := &runningSimulation{
		u: u, screen: sim, manager: manager, store: store, done: make(chan struct{}),
		mouse: make(chan simulationMouseEvent, 64), keys: make(chan *tcell.EventKey, 64),
	}
	// A post-draw acknowledgment proves both application capture and focused
	// child dispatch have completed. A queued snapshot alone can overtake an
	// unprocessed key; it must not make a no-op assertion pass prematurely.
	inputCapture := u.app.GetInputCapture()
	u.app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		r.pendingKey = event
		return inputCapture(event)
	})
	drawn := make(chan struct{}, 1)
	polling := make(chan struct{}, 1)
	u.app.SetAfterDrawFunc(func(tcell.Screen) {
		r.draws++
		if r.pendingKey != nil {
			select {
			// Drawing holds Application's mutex: acknowledge only; take the
			// snapshot (which reads GetFocus) in a later queued update.
			case r.keys <- r.pendingKey:
			default:
			}
			r.pendingKey = nil
		}
		select {
		case drawn <- struct{}{}:
		default:
		}
		if u.busy {
			select {
			case polling <- struct{}{}:
			default:
			}
		}
	})
	// Observe dispatch without replacing production behavior. An acknowledgment
	// followed by a queued read is an event-loop barrier, even when the event
	// must have no visible effect (for example, clicking behind a modal).
	capture := u.app.GetMouseCapture()
	u.app.SetMouseCapture(func(event *tcell.EventMouse, action tview.MouseAction) (*tcell.EventMouse, tview.MouseAction) {
		observed := simulationMouseEvent{event: event, action: action, draws: r.draws}
		if capture != nil {
			event, action = capture(event, action)
		}
		select {
		case r.mouse <- observed:
		default:
		}
		return event, action
	})
	go func() {
		r.runErr = u.run()
		close(r.done)
	}()
	t.Cleanup(func() { r.shutdown(t) })
	select {
	case <-drawn:
	case <-r.done:
		t.Fatalf("UI exited before its first draw: %v", r.runErr)
	case <-time.After(simulationTimeout):
		t.Fatal("UI did not draw its first frame")
	}
	// Even an empty store must finish its initial poll before shutdown; !busy
	// alone is also true before the poll has reached the event loop.
	select {
	case <-polling:
	case <-r.done:
		t.Fatalf("UI exited before its initial poll: %v", r.runErr)
	case <-time.After(simulationTimeout):
		t.Fatal("UI did not start its initial background poll")
	}
	r.wait(t, "initial background status refresh", func(f simulationFrame) bool {
		return !f.busy && len(u.states) == len(profiles)
	})
	return r
}

// update is used for every primitive read or change after Run starts. Test
// assertions stay on the test goroutine, never inside these callbacks.
func (r *runningSimulation) update(t *testing.T, fn func()) {
	t.Helper()
	select {
	case <-r.done:
		t.Fatalf("UI exited unexpectedly: %v", r.runErr)
	default:
	}
	r.u.app.QueueUpdateDraw(fn)
}

// frameOnLoop must be called on the application event loop. Reading screen
// cells there avoids retaining GetContents' mutable backing slice while Draw
// writes it. Skip wide-character continuation cells to preserve Chinese text.
func (r *runningSimulation) frameOnLoop() simulationFrame {
	u := r.u
	var text strings.Builder
	width, height := r.screen.Size()
	for y := 0; y < height; y++ {
		for x := 0; x < width; {
			main, combining, _, cellWidth := r.screen.GetContent(x, y)
			if main == 0 {
				main = ' '
			}
			text.WriteRune(main)
			text.WriteString(string(combining))
			if cellWidth < 1 {
				cellWidth = 1
			}
			x += cellWidth
		}
		text.WriteByte('\n')
	}
	page, _ := u.pages.GetFrontPage()
	selected, _ := u.selected()
	return simulationFrame{
		screen: text.String(), details: u.details.GetText(true), footer: u.footer.GetText(true),
		overlay: u.overlay, page: page, selected: selected.Name,
		profileFocus: u.profilesList.HasFocus(), detailsFocus: u.details.HasFocus(), actionsFocus: u.actions.HasFocus(),
		busy: u.busy, count: u.profilesList.GetItemCount(), index: u.profilesList.GetCurrentItem(),
		actionCount: u.actions.GetItemCount(), actionIndex: u.actions.GetCurrentItem(), focus: u.app.GetFocus(), draws: r.draws,
		detailContent: u.detailContent, contentFocus: u.detailContent != nil && u.detailContent.HasFocus(),
	}
}

func (r *runningSimulation) frame(t *testing.T) simulationFrame {
	t.Helper()
	var frame simulationFrame
	r.update(t, func() { frame = r.frameOnLoop() })
	return frame
}

func (r *runningSimulation) wait(t *testing.T, description string, condition func(simulationFrame) bool) simulationFrame {
	t.Helper()
	deadline := time.NewTimer(simulationTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	var frame simulationFrame
	for {
		var satisfied bool
		r.update(t, func() {
			frame = r.frameOnLoop()
			satisfied = condition(frame)
		})
		if satisfied {
			return frame
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s (page=%q overlay=%q selected=%q busy=%v)\n%s", description, frame.page, frame.overlay, frame.selected, frame.busy, frame.screen)
		case <-tick.C:
		}
	}
}

func (r *runningSimulation) key(key tcell.Key, ch rune) {
	r.u.app.QueueEvent(tcell.NewEventKey(key, ch, tcell.ModNone))
}

// press waits for the actual key's draw, not merely an already-true wait
// condition. Do not use it below the minimum terminal size: that draw path
// deliberately bypasses AfterDraw. It also detects accidental q/quit handling
// without attempting QueueUpdateDraw after the application has stopped.
func (r *runningSimulation) press(t *testing.T, key tcell.Key, ch rune) simulationFrame {
	t.Helper()
	event := tcell.NewEventKey(key, ch, tcell.ModNone)
	r.u.app.QueueEvent(event)
	deadline := time.NewTimer(simulationTimeout)
	defer deadline.Stop()
	for {
		select {
		case observed := <-r.keys:
			if observed == event {
				return r.frame(t)
			}
		case <-r.done:
			t.Fatalf("UI exited while processing keyboard input: %v", r.runErr)
		case <-deadline.C:
			t.Fatal("UI did not finish processing keyboard input")
		}
	}
}

func (r *runningSimulation) assertNoServiceActions(t *testing.T) {
	t.Helper()
	// Call only after an input acknowledgment/barrier. busy is set before
	// spawning service work, so draining it prevents missing a late fake call.
	r.wait(t, "background work drained before checking service calls", func(f simulationFrame) bool { return !f.busy })
	if actions, _ := r.manager.calls(); len(actions) != 0 {
		t.Fatalf("unexpected service actions: %v", actions)
	}
}

func (r *runningSimulation) mouseEvent(t *testing.T, x, y int, buttons tcell.ButtonMask, want tview.MouseAction) simulationFrame {
	t.Helper()
	event := tcell.NewEventMouse(x, y, buttons, tcell.ModNone)
	r.u.app.QueueEvent(event)
	deadline := time.NewTimer(simulationTimeout)
	defer deadline.Stop()
	for {
		select {
		case observed := <-r.mouse:
			if observed.event == event && observed.action == want {
				frame := r.frame(t)
				// frame captures the count before its own QueueUpdateDraw can
				// force a repaint. This catches wheel handlers that update the
				// selection but forget to return MouseConsumed to tview.
				if frame.draws <= observed.draws {
					t.Fatalf("mouse action %d did not redraw before the queued snapshot", want)
				}
				return frame
			}
		case <-r.done:
			t.Fatalf("UI exited while processing mouse input: %v", r.runErr)
		case <-deadline.C:
			t.Fatalf("UI did not process mouse action %d at %d,%d", want, x, y)
		}
	}
}

func (r *runningSimulation) click(t *testing.T, x, y int) simulationFrame {
	t.Helper()
	r.u.app.QueueEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	return r.mouseEvent(t, x, y, tcell.ButtonNone, tview.MouseLeftClick)
}

func (r *runningSimulation) shutdown(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
		if r.runErr != nil {
			t.Errorf("UI Run: %v", r.runErr)
		}
		return
	default:
	}
	// Drain background work before Stop: its completion uses QueueUpdateDraw,
	// which cannot complete after the event loop has exited. Stop is itself
	// queued, rather than mutating UI primitives from the test goroutine.
	deadline := time.Now().Add(simulationTimeout)
	for {
		stopped := false
		r.u.app.QueueUpdateDraw(func() {
			if !r.u.busy {
				r.u.stop()
				stopped = true
			}
		})
		if stopped {
			break
		}
		if time.Now().After(deadline) {
			r.key(tcell.KeyCtrlC, 0)
			t.Error("background operation did not finish before shutdown")
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-r.done:
		if r.runErr != nil {
			t.Errorf("UI Run: %v", r.runErr)
		}
	case <-time.After(simulationTimeout):
		t.Error("UI goroutine did not exit after Stop")
	}
}

func simulationProfiles() []config.Profile {
	return []config.Profile{
		{Name: "alpha", NetworkName: "办公室网络", NetworkSecret: "alpha-private-password", IPv4: "10.20.0.1", DevName: "tun-alpha"},
		{Name: "bravo", NetworkName: "branch-network", NetworkSecret: "bravo-private-password", IPv4: "10.20.0.2", DevName: "tun-bravo"},
		{Name: "charlie", NetworkName: "third-network", NetworkSecret: "charlie-private-password"},
	}
}

func TestSimulationMainRendering(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status service.Status
		want   string
	}{
		{"running", service.Status{Installed: true, Running: true, Enabled: true, PID: 4242}, "运行中 · PID 4242"},
		{"stopped", service.Status{Installed: true}, "已停止"},
		{"not installed", service.Status{}, "未安装服务"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			profiles := simulationProfiles()
			r := startSimulation(t, 180, 45, &simulationManager{status: tt.status}, profiles...)
			f := r.wait(t, "rendered service status", func(f simulationFrame) bool {
				return strings.Contains(f.screen, tt.want)
			})
			for _, want := range []string{"EasyTier TUI", "v-test", "simulation backend", "alpha", "bravo", "charlie", "办公室网络", "10.20.0.1", "easytier-tui-alpha", "********"} {
				if !strings.Contains(f.screen, want) {
					t.Errorf("screen missing %q\n%s", want, f.screen)
				}
			}
			for _, p := range profiles {
				if strings.Contains(f.screen, p.NetworkSecret) || strings.Contains(f.details, p.NetworkSecret) {
					t.Errorf("main view exposed the network secret for %s", p.Name)
				}
			}
			if tt.status.Enabled && !strings.Contains(f.screen, "开机自启: 开启") {
				t.Error("enabled service not shown as enabled")
			}
			_, statuses := r.manager.calls()
			for _, p := range profiles {
				found := false
				for _, name := range statuses {
					found = found || name == p.ServiceName()
				}
				if !found {
					t.Errorf("startup did not query %s", p.ServiceName())
				}
			}
		})
	}
}

func TestSimulationKeyboardProfileSelection(t *testing.T) {
	r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
	r.key(tcell.KeyDown, 0)
	r.wait(t, "Down selects bravo and updates details", func(f simulationFrame) bool {
		return f.selected == "bravo" && f.profileFocus && strings.Contains(f.screen, "branch-network")
	})
	r.key(tcell.KeyTab, 0)
	r.wait(t, "Tab focuses details", func(f simulationFrame) bool { return f.detailsFocus })
	r.key(tcell.KeyTab, 0)
	r.wait(t, "Tab focuses actions", func(f simulationFrame) bool { return f.actionsFocus })
	r.key(tcell.KeyBacktab, 0)
	r.key(tcell.KeyBacktab, 0)
	r.wait(t, "Shift+Tab returns to profiles", func(f simulationFrame) bool { return f.profileFocus })
	r.key(tcell.KeyUp, 0)
	r.wait(t, "Up selects alpha", func(f simulationFrame) bool {
		return f.selected == "alpha" && strings.Contains(f.screen, "办公室网络")
	})
	r.press(t, tcell.KeyEnter, 0)
	r.wait(t, "Enter starts the currently selected alpha profile", func(f simulationFrame) bool {
		return !f.busy && f.selected == "alpha" && f.overlay == "" && strings.Contains(f.footer, "操作完成: start · alpha")
	})
	if actions, _ := r.manager.calls(); !reflect.DeepEqual(actions, []string{"start:easytier-tui-alpha"}) {
		t.Fatalf("Enter dispatched actions = %v; want only start of alpha", actions)
	}
}

func TestSimulationMouseProfileSelection(t *testing.T) {
	r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
	var x, y, width, height int
	r.update(t, func() { x, y, width, height = r.u.profilesList.GetInnerRect() })
	if width < 2 || height < 3 {
		t.Fatalf("profile list has unusable inner rectangle: %d,%d %dx%d", x, y, width, height)
	}
	// List secondary text is disabled: item index 2 is the third inner row.
	// tview generates MouseLeftClick on release, not on Button1 alone.
	f := r.click(t, x+1, y+2)
	if f.index != 2 || f.selected != "charlie" {
		t.Fatalf("mouse click selected index=%d profile=%q, want index=2 charlie", f.index, f.selected)
	}
	// Do not wait for the periodic poll to repair a stale details callback:
	// the very first frame after the click must match the selected profile.
	if !strings.Contains(f.details, "third-network") || !strings.Contains(f.screen, "third-network") {
		t.Fatalf("mouse selected charlie but details did not update immediately\n%s", f.screen)
	}
	if f.overlay != "" || f.page != "main" || !f.profileFocus {
		t.Fatalf("selecting charlie opened an overlay or moved focus: page=%q overlay=%q", f.page, f.overlay)
	}
	r.assertNoServiceActions(t)
	// Clicking must only select, but Enter must still start that new selection
	// (not the profile that happened to be selected before the click).
	r.press(t, tcell.KeyEnter, 0)
	r.wait(t, "Enter starts mouse-selected charlie", func(f simulationFrame) bool {
		return !f.busy && f.selected == "charlie" && strings.Contains(f.footer, "操作完成: start · charlie")
	})
	if actions, _ := r.manager.calls(); !reflect.DeepEqual(actions, []string{"start:easytier-tui-charlie"}) {
		t.Fatalf("click then Enter dispatched actions = %v; want only start of charlie", actions)
	}
}

func TestSimulationConfirmationBlocksBackgroundMouse(t *testing.T) {
	for _, target := range []string{"profiles", "toolbar", "actions"} {
		t.Run(target, func(t *testing.T) {
			r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
			var x, y int
			r.update(t, func() {
				switch target {
				case "profiles":
					x, y, _, _ = r.u.profilesList.GetInnerRect()
					x++
					y++ // The second profile would change selection.
				case "toolbar":
					x, y, _, _ = r.u.toolbar.GetItem(0).GetRect()
					x++ // The New button would replace the confirmation.
				case "actions":
					x, y, _, _ = r.u.actions.GetInnerRect()
					x++
					y += 3 // Start would dispatch a service action.
				}
				r.u.action("stop")
			})
			before := r.wait(t, "confirmation overlay", func(f simulationFrame) bool {
				return f.overlay == "confirm" && f.page == "confirm"
			})
			var inside bool
			r.update(t, func() {
				_, modal := r.u.pages.GetFrontPage()
				mx, my, mw, mh := modal.GetRect()
				inside = x >= mx && x < mx+mw && y >= my && y < my+mh
			})
			if inside {
				t.Fatalf("test target %s at %d,%d is inside confirmation", target, x, y)
			}
			after := r.click(t, x, y)
			if after.overlay != "confirm" || after.page != "confirm" || after.focus != before.focus || after.selected != "alpha" || after.busy || after.actionIndex != before.actionIndex {
				t.Fatalf("outside click reached underlying %s: before=%+v after=%+v", target, before, after)
			}
			if actions, _ := r.manager.calls(); len(actions) != 0 {
				t.Fatalf("outside click dispatched service actions: %v", actions)
			}
			r.key(tcell.KeyEscape, 0)
			r.wait(t, "confirmation remains cancelable", func(f simulationFrame) bool { return f.overlay == "" && f.profileFocus })
		})
	}
}

func TestSimulationWheelNavigationDoesNotExecute(t *testing.T) {
	r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
	var px, py, ax, ay int
	r.update(t, func() {
		px, py, _, _ = r.u.profilesList.GetInnerRect()
		ax, ay, _, _ = r.u.actions.GetInnerRect()
	})
	for _, step := range []struct {
		buttons tcell.ButtonMask
		action  tview.MouseAction
		name    string
		network string
	}{
		{tcell.WheelUp, tview.MouseScrollUp, "alpha", "办公室网络"},
		{tcell.WheelDown, tview.MouseScrollDown, "bravo", "branch-network"},
		{tcell.WheelDown, tview.MouseScrollDown, "charlie", "third-network"},
		{tcell.WheelDown, tview.MouseScrollDown, "charlie", "third-network"},
		{tcell.WheelUp, tview.MouseScrollUp, "bravo", "branch-network"},
	} {
		f := r.mouseEvent(t, px+1, py+1, step.buttons, step.action)
		if f.selected != step.name || !strings.Contains(f.screen, step.network) || f.overlay != "" || f.busy {
			t.Fatalf("profile wheel did not select/render %s without activation: selected=%q overlay=%q busy=%v\n%s", step.name, f.selected, f.overlay, f.busy, f.screen)
		}
	}
	f := r.frame(t)
	if f.actionCount <= 7 {
		t.Fatalf("need more actions than fit in the viewport, got %d", f.actionCount)
	}
	for i := 1; i <= f.actionCount+1; i++ {
		f = r.mouseEvent(t, ax+1, ay+1, tcell.WheelDown, tview.MouseScrollDown)
		want := i
		if want >= f.actionCount {
			want = f.actionCount - 1
		}
		if f.actionIndex != want || f.overlay != "" || f.busy {
			t.Fatalf("action wheel step %d: index=%d want=%d overlay=%q busy=%v", i, f.actionIndex, want, f.overlay, f.busy)
		}
	}
	if !strings.Contains(f.screen, "删除配置") {
		t.Fatalf("wheel could not reveal the last action\n%s", f.screen)
	}
	for want := f.actionCount - 2; want >= 0; want-- {
		f = r.mouseEvent(t, ax+1, ay+1, tcell.WheelUp, tview.MouseScrollUp)
		if f.actionIndex != want || f.overlay != "" || f.busy {
			t.Fatalf("action wheel up: index=%d want=%d overlay=%q busy=%v", f.actionIndex, want, f.overlay, f.busy)
		}
	}
	f = r.mouseEvent(t, ax+1, ay+1, tcell.WheelUp, tview.MouseScrollUp)
	if f.actionIndex != 0 || !strings.Contains(f.screen, "编辑配置") {
		t.Fatalf("wheel did not clamp at the first action\n%s", f.screen)
	}
	if actions, _ := r.manager.calls(); len(actions) != 0 {
		t.Fatalf("wheel navigation dispatched service actions: %v", actions)
	}
}

func TestSimulationBackgroundActionPreservesSelection(t *testing.T) {
	started := make(chan string, 1)
	release := make(chan struct{})
	manager := &simulationManager{actionStarted: started, actionRelease: release}
	r := startSimulation(t, 140, 40, manager, simulationProfiles()...)
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock() // Release even on failure, before shutdown drains background work.
	r.key(tcell.KeyRune, 's')
	select {
	case action := <-started:
		if action != "start:easytier-tui-alpha" {
			t.Fatalf("unexpected dispatched action: %s", action)
		}
	case <-time.After(simulationTimeout):
		t.Fatal("background start did not reach service manager")
	}
	r.key(tcell.KeyDown, 0)
	r.wait(t, "select bravo while alpha's action is blocked", func(f simulationFrame) bool {
		return f.busy && f.selected == "bravo" && strings.Contains(f.screen, "branch-network")
	})
	unblock()
	f := r.wait(t, "alpha's background action completes", func(f simulationFrame) bool {
		return !f.busy && strings.Contains(f.footer, "操作完成: start · alpha")
	})
	if f.selected != "bravo" || !strings.Contains(f.details, "branch-network") || !strings.Contains(f.screen, "branch-network") {
		t.Fatalf("completion of alpha's action stole selection from bravo: selected=%q\n%s", f.selected, f.screen)
	}
	if actions, _ := manager.calls(); !reflect.DeepEqual(actions, []string{"start:easytier-tui-alpha"}) {
		t.Fatalf("background action calls = %v", actions)
	}
}

// simulationGlobalShortcutRunes mirrors every rune handled by ui.input. Keep
// q last so an accidental shortcut cannot hide earlier editing regressions.
const simulationGlobalShortcutRunes = "nuecisxrld?q"

type simulationEditor struct {
	content           tview.Primitive
	network, password *tview.InputField
}

func (r *runningSimulation) openEditor(t *testing.T, shortcut rune) simulationEditor {
	t.Helper()
	f := r.press(t, tcell.KeyRune, shortcut)
	if f.overlay != "" || f.page != "main" || f.detailContent == r.u.details || !f.contentFocus {
		t.Fatalf("editor did not open inline with focus: page=%q overlay=%q contentFocus=%v", f.page, f.overlay, f.contentFocus)
	}
	editor := simulationEditor{content: f.detailContent}
	r.update(t, func() {
		layout, ok := editor.content.(*tview.Flex)
		if !ok || layout.GetItemCount() < 3 {
			return
		}
		form, ok := layout.GetItem(layout.GetItemCount() - 3).(*profileEditorForm)
		if ok && form.GetFormItemCount() >= 2 {
			editor.network, _ = form.GetFormItem(0).(*tview.InputField)
			editor.password, _ = form.GetFormItem(1).(*tview.InputField)
		}
	})
	if editor.network == nil || editor.password == nil || f.focus != editor.network {
		t.Fatal("inline editor is missing its fields or initial network-name focus")
	}
	return editor
}

func assertSimulationEditorFocus(t *testing.T, f simulationFrame, editor simulationEditor, want tview.Primitive) {
	t.Helper()
	if f.overlay != "" || f.page != "main" || f.detailContent != editor.content || !f.contentFocus || f.focus != want {
		t.Fatalf("editor input opened an overlay, replaced the draft, or lost field focus: page=%q overlay=%q contentFocus=%v", f.page, f.overlay, f.contentFocus)
	}
}

func (r *runningSimulation) replaceEditorText(t *testing.T, editor simulationEditor, field *tview.InputField, text string) {
	t.Helper()
	// Exercise real editing events even when replacing an existing profile's
	// values; never bypass Application capture via SetText/InputHandler.
	for _, key := range []tcell.Key{tcell.KeyHome, tcell.KeyCtrlK} {
		assertSimulationEditorFocus(t, r.press(t, key, 0), editor, field)
	}
	for _, ch := range text {
		assertSimulationEditorFocus(t, r.press(t, tcell.KeyRune, ch), editor, field)
	}
	r.assertNoServiceActions(t)
}

func (r *runningSimulation) assertEditorDraft(t *testing.T, editor simulationEditor, network, password string) {
	t.Helper()
	var same bool
	r.update(t, func() {
		// InputField.GetText has no strip-tags argument. In particular, never
		// strip password markup or include its cleartext in a frame/diagnostic.
		same = r.u.detailContent == editor.content && editor.network.GetText() == network && editor.password.GetText() == password
	})
	if !same {
		t.Fatal("inline editor lost or changed an unsaved field")
	}
	f := r.frame(t)
	if strings.Contains(f.screen, password) || strings.Contains(f.details, password) {
		t.Fatal("editor or details exposed the unmasked network password")
	}
}

func TestSimulationEditorGlobalShortcutTextAndSave(t *testing.T) {
	for _, shortcut := range []rune{'n', 'e'} {
		t.Run(string(shortcut), func(t *testing.T) {
			r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
			before, err := r.store.Load()
			if err != nil {
				t.Fatal(err)
			}
			editor := r.openEditor(t, shortcut)
			network := "网络 " + simulationGlobalShortcutRunes + " 2026"
			password := " network-secret-qnicuxrld?s " + simulationGlobalShortcutRunes + " "
			r.replaceEditorText(t, editor, editor.network, network)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyTab, 0), editor, editor.password)
			r.replaceEditorText(t, editor, editor.password, password)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyBacktab, 0), editor, editor.network)
			r.assertEditorDraft(t, editor, network, password)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyTab, 0), editor, editor.password)
			r.press(t, tcell.KeyCtrlS, 0)
			wantCount := len(before)
			if shortcut == 'n' {
				wantCount++
			}
			f := r.wait(t, "Ctrl+S saves and restores inline details", func(f simulationFrame) bool {
				return !f.busy && f.overlay == "" && f.page == "main" && f.detailContent == r.u.details && f.profileFocus &&
					f.count == wantCount && strings.Contains(f.footer, "配置已保存") && strings.Contains(f.details, network)
			})
			after, err := r.store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if len(after) != wantCount {
				t.Fatalf("saved profile count = %d; want %d", len(after), wantCount)
			}
			found := false
			for _, p := range after {
				if p.Name != f.selected {
					continue
				}
				found = true
				if p.NetworkName != network || p.NetworkSecret != password {
					t.Fatal("Ctrl+S did not persist the exact network name and password (including spaces)")
				}
				if shortcut == 'e' {
					want := before[0]
					want.NetworkName, want.NetworkSecret, want.UpdatedAt = network, password, p.UpdatedAt
					if !reflect.DeepEqual(p, want) {
						t.Fatal("editing changed the profile identity or unrelated/hidden settings")
					}
				} else if !strings.HasPrefix(p.Name, "profile-") {
					t.Fatal("new profile did not retain its generated name")
				}
			}
			if !found {
				t.Fatal("saved profile is not selected")
			}
			for _, original := range before {
				if shortcut == 'e' && original.Name == "alpha" {
					continue
				}
				unchanged := false
				for _, p := range after {
					unchanged = unchanged || reflect.DeepEqual(p, original)
				}
				if !unchanged {
					t.Fatalf("saving changed unrelated profile %s", original.Name)
				}
			}
			r.assertNoServiceActions(t)
			// restoreDetails must also restore the global focus-ring entry.
			if f := r.press(t, tcell.KeyTab, 0); !f.detailsFocus || f.contentFocus != f.detailsFocus {
				t.Fatal("Tab after saving did not focus the restored details")
			}
		})
	}
}

func TestSimulationEditorFocusAwayAndBackPreservesDraft(t *testing.T) {
	for _, shortcut := range []rune{'n', 'e'} {
		t.Run(string(shortcut), func(t *testing.T) {
			r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
			editor := r.openEditor(t, shortcut)
			network := "草稿 " + simulationGlobalShortcutRunes
			password := " network-secret-qnicuxrld?s " + simulationGlobalShortcutRunes + " "
			r.replaceEditorText(t, editor, editor.network, network)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyTab, 0), editor, editor.password)
			r.replaceEditorText(t, editor, editor.password, password)
			var x, y int
			r.update(t, func() { x, y, _, _ = r.u.profilesList.GetInnerRect() })
			f := r.click(t, x+1, y+1) // Select bravo while leaving the draft open.
			if !f.profileFocus || f.selected != "bravo" || f.detailContent != editor.content || f.overlay != "" {
				t.Fatal("moving focus to another profile closed/replaced the inline draft")
			}
			r.assertNoServiceActions(t)
			r.assertEditorDraft(t, editor, network, password)
			// The global ring must now contain this editor, not hidden details.
			f = r.press(t, tcell.KeyTab, 0)
			if f.detailContent != editor.content || !f.contentFocus || f.detailsFocus || f.overlay != "" {
				t.Fatal("Tab from profiles did not return focus to the current inline editor")
			}
			// Re-entering a form may restore its last field or focus the first;
			// both must remain editable and keep the same draft.
			switch f.focus {
			case editor.network:
				network += "z"
			case editor.password:
				password += "z"
			default:
				t.Fatal("returning to the editor did not focus an input field")
			}
			r.press(t, tcell.KeyEnd, 0)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyRune, 'z'), editor, f.focus)
			r.assertEditorDraft(t, editor, network, password)
			r.press(t, tcell.KeyEscape, 0)
			r.wait(t, "Escape restores bravo details after refocusing editor", func(f simulationFrame) bool {
				return f.detailContent == r.u.details && f.profileFocus && f.selected == "bravo" && f.overlay == "" && strings.Contains(f.details, "branch-network")
			})
			r.assertNoServiceActions(t)
		})
	}
}

func TestSimulationEditorNotesReturnFocusToForm(t *testing.T) {
	for _, shortcut := range []rune{'n', 'e'} {
		t.Run(string(shortcut), func(t *testing.T) {
			r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
			editor := r.openEditor(t, shortcut)
			var notes []tview.Primitive
			var lastButton *tview.Button
			r.update(t, func() {
				layout := editor.content.(*tview.Flex)
				form := layout.GetItem(layout.GetItemCount() - 3).(*profileEditorForm)
				lastButton = form.GetButton(form.GetButtonCount() - 1)
				for i := 0; i < layout.GetItemCount(); i++ {
					if note, ok := layout.GetItem(i).(*tview.TextView); ok {
						notes = append(notes, note)
					}
				}
			})
			for i, note := range notes {
				for _, key := range []tcell.Key{tcell.KeyTab, tcell.KeyBacktab} {
					var x, y int
					r.update(t, func() { x, y, _, _ = note.GetRect() })
					// TextView takes focus on mouse-down. Observe that event,
					// then release before the key; rapid releases may be
					// classified as double-clicks rather than single clicks.
					f := r.mouseEvent(t, x+1, y, tcell.Button1, tview.MouseLeftDown)
					r.u.app.QueueEvent(tcell.NewEventMouse(x+1, y, tcell.ButtonNone, tcell.ModNone))
					if f.focus != note {
						t.Fatalf("click did not focus editor note %d", i)
					}
					want := tview.Primitive(editor.network)
					if key == tcell.KeyBacktab {
						want = lastButton
					}
					assertSimulationEditorFocus(t, r.press(t, key, 0), editor, want)
				}
			}
			r.press(t, tcell.KeyEscape, 0)
			r.assertNoServiceActions(t)
		})
	}
}

func TestSimulationEditorEscapeReturnsMain(t *testing.T) {
	r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
	before, err := r.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, shortcut := range []rune{'e', 'n'} {
		t.Run(string(shortcut), func(t *testing.T) {
			editor := r.openEditor(t, shortcut)
			network := "取消草稿 " + simulationGlobalShortcutRunes
			password := " network-secret-qnicuxrld?s " + simulationGlobalShortcutRunes + " "
			r.replaceEditorText(t, editor, editor.network, network)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyTab, 0), editor, editor.password)
			r.replaceEditorText(t, editor, editor.password, password)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyBacktab, 0), editor, editor.network)
			r.assertEditorDraft(t, editor, network, password)
			r.press(t, tcell.KeyEscape, 0)
			r.wait(t, "Escape closes editor and restores profile focus", func(f simulationFrame) bool {
				return f.overlay == "" && f.page == "main" && f.detailContent == r.u.details && f.profileFocus && strings.Contains(f.screen, "办公室网络")
			})
			if f := r.press(t, tcell.KeyTab, 0); !f.detailsFocus {
				t.Fatal("Tab after cancel did not focus the restored details")
			}
			if f := r.press(t, tcell.KeyBacktab, 0); !f.profileFocus {
				t.Fatal("Shift+Tab after cancel did not return to profiles")
			}
		})
	}
	after, err := r.store.Load()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("canceling editor changed persisted profiles: err=%v", err)
	}
	r.assertNoServiceActions(t)
}

func TestSimulationHelpEscape(t *testing.T) {
	r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
	r.key(tcell.KeyRune, '?')
	r.wait(t, "help renders", func(f simulationFrame) bool {
		return f.overlay == "help" && f.page == "help" && strings.Contains(f.screen, "Ctrl+R")
	})
	r.key(tcell.KeyEscape, 0)
	r.wait(t, "Escape closes help", func(f simulationFrame) bool {
		return f.overlay == "" && f.page == "main" && f.profileFocus
	})
}

func TestSimulationEmptyProfiles(t *testing.T) {
	r := startSimulation(t, 100, 30, &simulationManager{})
	r.wait(t, "empty state renders", func(f simulationFrame) bool {
		return f.count == 0 && strings.Contains(f.screen, "还没有配置")
	})
	r.key(tcell.KeyDown, 0)
	r.key(tcell.KeyUp, 0)
	r.key(tcell.KeyEnter, 0)
	r.key(tcell.KeyRune, 'x')
	r.wait(t, "service action without a profile is rejected", func(f simulationFrame) bool {
		return f.count == 0 && f.overlay == "" && strings.Contains(f.footer, "请先新建或选择配置")
	})
	r.key(tcell.KeyRune, '?')
	r.wait(t, "empty UI remains responsive", func(f simulationFrame) bool { return f.overlay == "help" })
	r.key(tcell.KeyEscape, 0)
	r.wait(t, "empty UI returns from help", func(f simulationFrame) bool { return f.overlay == "" && f.profileFocus })
	if actions, _ := r.manager.calls(); len(actions) != 0 {
		t.Fatalf("empty selection dispatched actions: %v", actions)
	}
}

func TestSimulationSmallTerminal(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {69, 24}, {70, 23}, {1, 1}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
			before, err := r.store.Load()
			if err != nil {
				t.Fatal(err)
			}
			editor := r.openEditor(t, 'e')
			network := "缩放草稿 " + simulationGlobalShortcutRunes
			password := " network-secret-qnicuxrld?s " + simulationGlobalShortcutRunes + " "
			r.replaceEditorText(t, editor, editor.network, network)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyTab, 0), editor, editor.password)
			r.replaceEditorText(t, editor, editor.password, password)
			// The warning path intentionally bypasses AfterDraw. Start normally
			// and resize on the event loop, then inspect the completed draw.
			r.update(t, func() { r.screen.SetSize(size[0], size[1]) })
			f := r.frame(t)
			if size[0] == 40 && !strings.Contains(f.screen, "窗口太小") {
				t.Fatalf("small-terminal warning missing\n%s", f.screen)
			}
			if strings.Contains(f.screen, "EasyTier TUI") {
				t.Fatalf("main UI drawn over small-terminal warning\n%s", f.screen)
			}
			if f.detailContent != editor.content || f.focus != editor.password || f.overlay != "" {
				t.Fatal("shrinking the terminal replaced the inline editor or lost field focus")
			}
			r.assertEditorDraft(t, editor, network, password)
			// QueueUpdateDraw runs the real before-draw size check; no
			// production hooks are replaced.
			r.update(t, func() { r.screen.SetSize(140, 40) })
			f = r.wait(t, "main page and inline editor after terminal grows", func(f simulationFrame) bool {
				return f.page == "main" && strings.Contains(f.screen, "EasyTier TUI") && f.detailContent == editor.content && f.contentFocus
			})
			assertSimulationEditorFocus(t, f, editor, editor.password)
			r.assertEditorDraft(t, editor, network, password)
			// Verify the preserved draft remains editable through the real
			// application after resize, not just retained in detached widgets.
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyEnd, 0), editor, editor.password)
			assertSimulationEditorFocus(t, r.press(t, tcell.KeyRune, 'z'), editor, editor.password)
			r.assertEditorDraft(t, editor, network, password+"z")
			r.press(t, tcell.KeyEscape, 0)
			r.wait(t, "resized draft remains cancelable", func(f simulationFrame) bool {
				return f.detailContent == r.u.details && f.profileFocus && f.overlay == ""
			})
			after, err := r.store.Load()
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatalf("resizing/canceling editor changed persisted profiles: err=%v", err)
			}
			r.assertNoServiceActions(t)
		})
	}
}

func TestSimulationServiceConfirmationCancellation(t *testing.T) {
	for _, action := range []string{"stop", "restart", "uninstall", "delete"} {
		for _, cancelKey := range []tcell.Key{tcell.KeyEscape, tcell.KeyEnter} {
			t.Run(fmt.Sprintf("%s/%s", action, tcell.KeyNames[cancelKey]), func(t *testing.T) {
				r := startSimulation(t, 140, 40, &simulationManager{status: service.Status{Installed: true}}, simulationProfiles()...)
				before, err := r.store.Load()
				if err != nil {
					t.Fatal(err)
				}
				r.update(t, func() { r.u.action(action) })
				r.wait(t, "confirmation names the current service", func(f simulationFrame) bool {
					return f.overlay == "confirm" && strings.Contains(f.screen, "当前对象: alpha") && strings.Contains(f.screen, "easytier-tui-alpha")
				})
				// Enter activates the default first button, 取消, not 确认.
				r.key(cancelKey, 0)
				r.wait(t, "confirmation canceled", func(f simulationFrame) bool {
					return f.overlay == "" && f.page == "main" && f.profileFocus && !f.busy
				})
				if actions, _ := r.manager.calls(); len(actions) != 0 {
					t.Fatalf("canceled confirmation dispatched service actions: %v", actions)
				}
				after, err := r.store.Load()
				if err != nil || !reflect.DeepEqual(before, after) {
					t.Fatalf("canceled confirmation changed profiles: err=%v", err)
				}
			})
		}
	}
}

func TestSimulationCtrlCStopsRun(t *testing.T) {
	r := startSimulation(t, 100, 30, &simulationManager{}, config.Profile{Name: "alpha"})
	r.key(tcell.KeyCtrlC, 0)
	select {
	case <-r.done:
		if r.runErr != nil {
			t.Fatalf("UI Run after Ctrl+C: %v", r.runErr)
		}
	case <-time.After(simulationTimeout):
		t.Fatal("Ctrl+C did not stop UI Run")
	}
	select {
	case <-r.u.done:
	default:
		t.Error("Ctrl+C did not signal background workers to stop")
	}
	if actions, _ := r.manager.calls(); len(actions) != 0 {
		t.Fatalf("exiting UI dispatched service actions: %v", actions)
	}
}

func TestSimulationBackgroundStatusError(t *testing.T) {
	manager := &simulationManager{statusErr: errors.New("backend status unavailable [red]")}
	r := startSimulation(t, 160, 40, manager, config.Profile{Name: "alpha", NetworkSecret: "never-display-this"})
	f := r.wait(t, "background status error rendered", func(f simulationFrame) bool {
		return !f.busy && strings.Contains(f.screen, "查询失败: backend status unavailable [red]") && strings.Contains(f.screen, "1 个实例状态查询失败")
	})
	if strings.Contains(f.screen, "never-display-this") {
		t.Error("status error view exposed network secret")
	}
	// Recovery also goes through the background refresh and fake's mutex.
	manager.mu.Lock()
	manager.statusErr = nil
	manager.status = service.Status{Installed: true, Running: true, PID: 6789}
	manager.mu.Unlock()
	r.key(tcell.KeyF5, 0)
	r.wait(t, "manual refresh recovers from status error", func(f simulationFrame) bool {
		return !f.busy && strings.Contains(f.screen, "运行中 · PID 6789") && strings.Contains(f.footer, "状态已刷新")
	})
}
