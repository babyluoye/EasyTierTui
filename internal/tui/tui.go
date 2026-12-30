// Package tui implements the full-screen keyboard and mouse interface.
package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/easytier/easytier-tui/internal/app"
	"github.com/easytier/easytier-tui/internal/config"
	"github.com/easytier/easytier-tui/internal/service"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

type instanceState struct {
	status service.Status
	err    error
}

type ui struct {
	controller              *app.Controller
	app                     *tview.Application
	pages                   *tview.Pages
	header, details, footer *tview.TextView
	profilesList, actions   *tview.List
	detailPane              *tview.Flex
	detailContent           tview.Primitive
	editor                  tview.Primitive
	toolbar                 *tview.Flex
	profiles                []config.Profile
	states                  map[string]instanceState
	focus                   []tview.Primitive
	overlay                 string
	busy                    bool
	small                   bool
	version                 string
	done                    chan struct{}
	once                    sync.Once
}

// Run opens the alternate terminal screen and restores the terminal on exit.
func Run(controller *app.Controller) error {
	u, err := newUI(controller)
	if err != nil {
		return err
	}
	return u.run()
}

func newUI(controller *app.Controller) (*ui, error) {
	profiles, err := controller.Profiles()
	if err != nil {
		return nil, err
	}
	u := &ui{controller: controller, app: tview.NewApplication(), pages: tview.NewPages(), profiles: profiles, states: make(map[string]instanceState), done: make(chan struct{}), version: controller.Version()}
	u.build()
	return u, nil
}

func (u *ui) run() error {
	// Begin background updates only after Application has entered its event loop.
	var started sync.Once
	warning := tview.NewTextView().SetTextAlign(tview.AlignCenter).SetText("\n窗口太小，请将终端调整至至少 70 × 24。\n\nq / Ctrl+C 退出；调整大小后自动恢复。")
	u.app.SetBeforeDrawFunc(func(screen tcell.Screen) bool {
		width, height := screen.Size()
		u.small = width < 70 || height < 24
		started.Do(func() { go u.poll() })
		// Drawing holds Application's mutex: changing Pages here would move
		// focus through SetFocus and deadlock. Draw the size warning directly.
		if u.small {
			warning.SetRect(0, 0, width, height)
			warning.Draw(screen)
			return true
		}
		return false
	})
	defer u.once.Do(func() { close(u.done) })
	return u.app.SetRoot(u.pages, true).EnableMouse(true).EnablePaste(true).Run()
}

func (u *ui) poll() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-u.done:
			return
		default:
		}
		u.app.QueueUpdateDraw(func() {
			if !u.busy && u.overlay == "" {
				u.refresh(false)
			}
		})
		select {
		case <-u.done:
			return
		case <-ticker.C:
		}
	}
}

func (u *ui) build() {
	u.header = tview.NewTextView().SetDynamicColors(true)
	u.header.SetBackgroundColor(themeSurface)
	u.footer = tview.NewTextView().SetDynamicColors(true)
	u.profilesList = lightList().ShowSecondaryText(false).SetHighlightFullLine(true)
	u.profilesList.SetBorder(true).SetTitle(" 配置 ↑↓ / Enter 启动 ")
	u.profilesList.SetChangedFunc(func(index int, _ string, _ string, _ rune) { u.showDetailsAt(index) })
	// Activation is keyboard-only: tview also invokes selected callbacks on
	// mouse clicks, before updating the current item. Browsing must not start
	// either the old selection or the clicked profile.
	u.profilesList.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEnter {
			u.action("start")
			return nil
		}
		return event
	})
	u.details = tview.NewTextView().SetDynamicColors(true).SetScrollable(true).SetWrap(true)
	u.details.SetBorder(true).SetTitle(" 配置与服务详情 ")
	u.actions = lightList().ShowSecondaryText(false).SetHighlightFullLine(true)
	u.actions.SetBorder(true).SetTitle(" 操作 ↑↓ / Enter ")
	wheelNavigation(u.profilesList)
	wheelNavigation(u.actions)
	for _, action := range []struct{ label, id string }{
		{"编辑配置 (e)", "edit"}, {"复制配置 (c)", "copy"}, {"安装 / 更新服务 (i)", "install"},
		{"启动服务 (s)", "start"}, {"停止服务 (x)", "stop"}, {"重启服务 (r)", "restart"},
		{"查看日志 (l)", "logs"}, {"启用开机自启", "enable"}, {"取消开机自启", "disable"},
		{"卸载服务", "uninstall"}, {"删除配置 (d)", "delete"},
	} {
		id := action.id
		u.actions.AddItem(action.label, "", 0, func() { u.action(id) })
	}
	u.toolbar = tview.NewFlex()
	u.focus = []tview.Primitive{u.profilesList, u.details, u.actions}
	for _, item := range []struct {
		label string
		fn    func()
	}{
		{"新建 (n)", func() { u.edit(config.Profile{}, false) }},
		{"更新 (u)", u.download}, {"刷新 (F5)", func() { u.refresh(true) }},
		{"帮助 (?)", u.help}, {"退出 (q)", u.quit},
	} {
		button := lightButton(item.label).SetSelectedFunc(item.fn)
		u.toolbar.AddItem(button, 0, 1, false)
		u.focus = append(u.focus, button)
	}
	u.detailPane = tview.NewFlex().SetDirection(tview.FlexRow).AddItem(u.details, 0, 1, false)
	u.detailContent = u.details
	right := tview.NewFlex().SetDirection(tview.FlexRow).AddItem(u.detailPane, 0, 1, false).AddItem(u.actions, 9, 0, false)
	body := tview.NewFlex().AddItem(u.profilesList, 25, 0, true).AddItem(right, 0, 1, false)
	root := tview.NewFlex().SetDirection(tview.FlexRow).AddItem(u.header, 2, 0, false).AddItem(u.toolbar, 1, 0, false).AddItem(body, 0, 1, true).AddItem(u.footer, 2, 0, false)
	u.pages.AddPage("main", root, true, true)
	u.app.SetInputCapture(u.input)
	u.app.SetMouseCapture(func(event *tcell.EventMouse, action tview.MouseAction) (*tcell.EventMouse, tview.MouseAction) {
		if u.small {
			return nil, action
		}
		return event, action
	})
	u.rebuildProfiles("")
	u.message("就绪：n 新建配置；Tab 切换区域；? 查看帮助", false)
	u.app.SetFocus(u.profilesList)
}

func (u *ui) input(event *tcell.EventKey) *tcell.EventKey {
	if event.Key() == tcell.KeyCtrlC {
		u.stop()
		return nil
	}
	if u.small {
		if event.Key() == tcell.KeyRune && event.Rune() == 'q' {
			u.stop()
		}
		return nil
	}
	if u.overlay != "" {
		return event
	}
	// Application capture runs before the focused field's handler. Let the
	// editor own text, Tab/Shift+Tab, save and cancel while it has focus;
	// otherwise ordinary letters can trigger destructive global shortcuts.
	if u.editor != nil && u.editor.HasFocus() {
		return event
	}
	switch event.Key() {
	case tcell.KeyTab, tcell.KeyBacktab:
		index := 0
		for i, p := range u.focus {
			if p.HasFocus() {
				index = i
				break
			}
		}
		step := 1
		if event.Key() == tcell.KeyBacktab {
			step = -1
		}
		u.app.SetFocus(u.focus[(index+step+len(u.focus))%len(u.focus)])
		return nil
	case tcell.KeyF5:
		u.refresh(true)
		return nil
	case tcell.KeyEscape:
		if u.detailContent != nil && u.detailContent != u.details {
			u.restoreDetails()
			return nil
		}
		u.app.SetFocus(u.profilesList)
		return nil
	}
	if event.Key() == tcell.KeyRune {
		switch event.Rune() {
		case 'q':
			u.quit()
		case 'n':
			u.edit(config.Profile{}, false)
		case 'u':
			u.download()
		case '?':
			u.help()
		case 'e':
			u.action("edit")
		case 'c':
			u.action("copy")
		case 'i':
			u.action("install")
		case 's':
			u.action("start")
		case 'x':
			u.action("stop")
		case 'r':
			u.action("restart")
		case 'l':
			u.action("logs")
		case 'd':
			u.action("delete")
		default:
			return event
		}
		return nil
	}
	return event
}

func (u *ui) selected() (config.Profile, bool) {
	index := u.profilesList.GetCurrentItem()
	if index < 0 || index >= len(u.profiles) {
		return config.Profile{}, false
	}
	return u.profiles[index], true
}

func (u *ui) rebuildProfiles(selected string) {
	// Clear invokes changed callbacks, so keep the backing slice intact.
	u.profilesList.Clear()
	index := 0
	for i, p := range u.profiles {
		text := p.Name
		if state, ok := u.states[p.Name]; ok {
			switch {
			case state.err != nil:
				text = "! " + text
			case state.status.Running:
				text = "● " + text
			default:
				text = "○ " + text
			}
		}
		u.profilesList.AddItem(tview.Escape(text), "", 0, nil)
		if p.Name == selected {
			index = i
		}
	}
	if len(u.profiles) > 0 {
		u.profilesList.SetCurrentItem(index)
	}
	u.profilesList.SetTitle(fmt.Sprintf(" 配置 (%d) ↑↓ ", len(u.profiles)))
	u.header.SetText(fmt.Sprintf(" [::b]EasyTier TUI[::-]  |  EasyTier %s  |  %s\n %s", escape(empty(u.version, "未安装")), escape(u.controller.Manager.Backend()), escape(u.controller.Store.Root)))
	u.showDetails()
}

func (u *ui) showDetails() {
	u.showDetailsAt(u.profilesList.GetCurrentItem())
}

func (u *ui) showDetailsAt(index int) {
	if u.details == nil {
		return
	}
	if index < 0 || index >= len(u.profiles) {
		u.details.SetText("\n 还没有配置。\n\n 点击“新建”或按 n 创建第一个 EasyTier 实例。\n\n 支持多个实例同时运行，退出界面不会停止服务。")
		return
	}
	p := u.profiles[index]
	state, known := u.states[p.Name]
	status := "正在获取状态…"
	if known {
		status = statusText(state.status)
		if state.err != nil {
			status = "查询失败: " + state.err.Error()
		}
	}
	auto := "关闭"
	if state.status.Enabled {
		auto = "开启"
	}
	dhcp := "关闭"
	ipv4 := empty(p.IPv4, "未设置（仅转发）")
	if p.DHCP {
		dhcp = "开启（自动获取 IPv4）"
		ipv4 = "自动获取，实际地址请查看服务日志"
	}
	text := fmt.Sprintf("[::b]%s[::-]\n状态: %s\n开机自启: %s\n服务: %s\n\n网络名称: %s\n网络密码: %s\nDHCP: %s\nIPv4: %s\n主机名称: %s\n主节点: %s\n\n实例名称: %s\n虚拟网卡: %s   MTU: %s\n监听地址: %s\n额外参数: %s\n\n工作目录: %s\n日志: %s\n\n编辑已安装配置后，请安装/更新服务，再手动重启。",
		escape(p.Name), escape(status), auto, escape(p.ServiceName()), escape(p.NetworkName), secret(p.NetworkSecret), dhcp, escape(ipv4), escape(p.Hostname), escape(strings.Join(p.Peers, ", ")), escape(p.InstanceName), escape(p.DevName), escape(p.MTU), escape(strings.Join(p.Listeners, ", ")), escape(formatArgs(p.ExtraArgs)), escape(p.ConfigDir(u.controller.Store.Root)), escape(u.logLocation(p)))
	u.details.SetText(text)
}

func (u *ui) logLocation(p config.Profile) string {
	if u.controller.Manager.Backend() == "systemd --user" {
		return "journalctl --user-unit " + p.ServiceName()
	}
	return filepath.Join(u.controller.Store.LogsDir, p.ServiceName()+".log")
}

func (u *ui) message(text string, failed bool) {
	color := themeText
	if failed {
		color = themeError
	}
	u.footer.SetText(fmt.Sprintf("[%s]%s[-]\n[%s]Tab/Shift+Tab 切换 · Enter 确认 · Esc 返回 · 鼠标点击/滚轮 · ? 帮助[-]", color.String(), escape(text), themeMuted.String()))
}

// background serializes slow service/network operations without blocking input.
func (u *ui) background(label string, work func() func()) bool {
	if u.busy {
		u.message("操作执行中，请稍候…", false)
		return false
	}
	u.busy = true
	if label != "" {
		u.message(label, false)
	}
	go func() {
		apply := work()
		select {
		case <-u.done:
			return
		default:
		}
		u.app.QueueUpdateDraw(func() { u.busy = false; apply() })
	}()
	return true
}

func (u *ui) refresh(manual bool) {
	if u.busy {
		if manual {
			u.message("操作执行中，完成后会刷新", false)
		}
		return
	}
	label := ""
	if manual {
		label = "正在刷新状态…"
	}
	u.background(label, func() func() {
		profiles, err := u.controller.Profiles()
		states := make(map[string]instanceState)
		if err == nil {
			for _, p := range profiles {
				status, e := u.controller.Manager.Status(p.ServiceName())
				states[p.Name] = instanceState{status, e}
			}
		}
		version := u.controller.Version()
		return func() {
			if err != nil {
				u.message("读取配置失败: "+err.Error(), true)
				return
			}
			selected, _ := u.selected()
			u.profiles = profiles
			u.states = states
			u.version = version
			u.rebuildProfiles(selected.Name)
			failures := 0
			for _, state := range states {
				if state.err != nil {
					failures++
				}
			}
			if failures > 0 {
				u.message(fmt.Sprintf("%d 个实例状态查询失败，选择配置查看详情", failures), true)
			} else if manual {
				u.message("状态已刷新 · "+time.Now().Format("15:04:05"), false)
			}
		}
	})
}

func (u *ui) action(action string) {
	if u.busy {
		u.message("操作执行中，请稍候…", false)
		return
	}
	p, ok := u.selected()
	if !ok {
		u.message("请先新建或选择配置", true)
		return
	}
	switch action {
	case "edit":
		u.edit(p, true)
	case "copy":
		u.edit(u.controller.CopyDraft(p), false)
	case "logs":
		u.logs(p)
	case "delete", "uninstall", "stop", "restart":
		labels := map[string]string{"delete": "删除配置及其服务定义（不会删除历史日志）", "uninstall": "停止并卸载服务", "stop": "停止服务", "restart": "重启服务"}
		u.confirm(fmt.Sprintf("%s\n\n当前对象: %s\n服务: %s", labels[action], p.Name, p.ServiceName()), func() { u.execute(action, p) })
	default:
		u.execute(action, p)
	}
}

func (u *ui) execute(action string, p config.Profile) {
	u.background("正在执行 "+action+" · "+p.Name, func() func() {
		var err error
		if action == "delete" {
			err = u.controller.Delete(p)
		} else {
			err = u.controller.Execute(action, p)
		}
		profiles, loadErr := u.controller.Profiles()
		status, statusErr := u.controller.Manager.Status(p.ServiceName())
		return func() {
			selected, _ := u.selected()
			if loadErr == nil {
				u.profiles = profiles
			}
			u.states[p.Name] = instanceState{status, statusErr}
			u.rebuildProfiles(selected.Name)
			if err != nil {
				u.message(p.Name+": "+err.Error(), true)
			} else if loadErr != nil {
				u.message("操作完成，但读取配置失败: "+loadErr.Error(), true)
			} else {
				u.message("操作完成: "+action+" · "+p.Name, false)
			}
		}
	})
}

func (u *ui) edit(profile config.Profile, editing bool) {
	if u.busy {
		u.message("操作执行中，请稍候…", false)
		return
	}
	editor := profileEditor(profile, editing, func(p config.Profile) error {
		if err := u.controller.Save(p, !editing); err != nil {
			return err
		}
		profiles, err := u.controller.Profiles()
		if err != nil {
			return err
		}
		u.profiles = profiles
		u.closeOverlay()
		u.rebuildProfiles(p.Name)
		u.message("配置已保存 · "+p.Name+"（已安装服务需更新定义并手动重启）", false)
		return nil
	}, u.closeOverlay)
	u.showDetailContent(editor)
	u.editor = editor
}

// modalLayer prevents unhandled mouse events (including clicks outside a
// centered confirmation) from reaching controls on the page behind the dialog.
type modalLayer struct{ tview.Primitive }

func (m *modalLayer) MouseHandler() func(tview.MouseAction, *tcell.EventMouse, func(tview.Primitive)) (bool, tview.Primitive) {
	return func(action tview.MouseAction, event *tcell.EventMouse, setFocus func(tview.Primitive)) (bool, tview.Primitive) {
		if handler := m.Primitive.MouseHandler(); handler != nil {
			_, capture := handler(action, event, setFocus)
			return true, capture
		}
		return true, nil
	}
}

func (u *ui) showOverlay(name string, primitive tview.Primitive) {
	if u.overlay != "" {
		u.pages.RemovePage(u.overlay)
	}
	layer := &modalLayer{Primitive: primitive}
	u.overlay = name
	u.pages.AddPage(name, layer, true, true)
	u.app.SetFocus(layer)
}
func (u *ui) showDetailContent(content tview.Primitive) {
	// Keep the global focus cycle tied to the visible pane, never to a
	// detached details widget. Mouse users can leave the editor and Tab back.
	for i, primitive := range u.focus {
		if primitive == u.detailContent {
			u.focus[i] = content
		}
	}
	u.editor = nil
	u.detailPane.Clear()
	u.detailContent = content
	u.detailPane.AddItem(content, 0, 1, true)
	u.app.SetFocus(content)
}

func (u *ui) restoreDetails() {
	u.showDetailContent(u.details)
	u.app.SetFocus(u.profilesList)
}

func (u *ui) closeOverlay() {
	if u.overlay != "" {
		u.pages.RemovePage(u.overlay)
		u.overlay = ""
	}
	if u.detailContent != nil && u.detailContent != u.details {
		u.restoreDetails()
		return
	}
	u.app.SetFocus(u.profilesList)
}
func (u *ui) confirm(text string, yes func()) {
	modal := lightModal().SetText(text).AddButtons([]string{"取消", "确认"})
	modal.SetDoneFunc(func(index int, _ string) {
		u.closeOverlay()
		if index == 1 {
			yes()
		}
	})
	modal.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			u.closeOverlay()
			return nil
		}
		return event
	})
	u.showOverlay("confirm", modal)
}

func (u *ui) download() {
	if u.busy {
		u.message("操作执行中，请稍候…", false)
		return
	}
	u.confirm("下载并安装当前平台的最新 EasyTier？\n\n将替换已安装的二进制文件。\n现有配置保留，运行中的服务不会自动重启。", func() {
		u.background("正在查询并下载最新 EasyTier…（可以继续浏览界面）", func() func() {
			version, err := u.controller.Download()
			return func() {
				if err != nil {
					u.message("下载失败: "+err.Error(), true)
				} else {
					u.version = version
					p, _ := u.selected()
					u.rebuildProfiles(p.Name)
					u.message("已安装 EasyTier "+version+"；服务未自动重启", false)
				}
			}
		})
	})
}

func (u *ui) logs(p config.Profile) {
	view := tview.NewTextView().SetScrollable(true).SetWrap(false)
	view.SetBorder(true).SetTitle(" 日志 · " + tview.Escape(p.Name) + " · ↑↓ PgUp/PgDn Home/End ")
	view.SetText("正在读取日志…")
	load := func() {
		u.background("正在读取日志 · "+p.Name, func() func() {
			logs, err := u.controller.Manager.Logs(p.ServiceName(), 50)
			return func() {
				if err != nil {
					view.SetText("读取日志失败: " + err.Error())
					u.message("读取日志失败 · "+p.Name, true)
				} else {
					if logs == "" {
						logs = "暂无日志"
					}
					view.SetText(logs).ScrollToEnd()
					u.message("日志已刷新 · "+p.Name, false)
				}
			}
		})
	}
	buttons := lightForm().AddButton("刷新 (Ctrl+R)", load).AddButton("关闭 (Esc)", u.closeOverlay)
	buttons.SetButtonsAlign(tview.AlignCenter)
	layout := tview.NewFlex().SetDirection(tview.FlexRow).AddItem(view, 0, 1, true).AddItem(buttons, 3, 0, false)
	layout.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyEscape:
			u.closeOverlay()
			return nil
		case tcell.KeyCtrlR:
			load()
			return nil
		case tcell.KeyTab, tcell.KeyBacktab:
			if view.HasFocus() {
				u.app.SetFocus(buttons)
			} else {
				u.app.SetFocus(view)
			}
			return nil
		}
		return event
	})
	u.showDetailContent(layout)
	load()
}

func (u *ui) help() {
	text := `EasyTier TUI — 键盘 / 鼠标

Tab / Shift+Tab   在列表、详情、操作和按钮间切换
↑ ↓ / Enter      选择配置 / 启动当前配置或执行操作
PgUp PgDn        滚动详情与日志；鼠标滚轮同样可用
n / e / c / d    新建 / 编辑 / 复制 / 删除配置
s / x / r        启动 / 停止 / 重启服务
i / l            安装更新服务 / 查看日志
u / F5           下载更新 EasyTier / 刷新状态
Esc              关闭弹窗或返回配置列表
q / Ctrl+C       退出界面，不停止运行中的服务

表单：网络名称、网络密码、DHCP、IPv4、主机名称、主节点。
开启 DHCP 后自动获取 IPv4；关闭后可手动填写地址。
其他参数和配置名称在“高级设置”；Ctrl+S 保存，Esc 取消。
日志：Ctrl+R 刷新，Home/End 跳至开头/结尾。
复制会清空名称、IP、网卡、实例名和监听，请重新设置避免冲突。
开机自启仅 systemd 后端支持，直接进程后端会返回明确错误。
状态每 3 秒刷新；网络和服务操作在后台执行。
鼠标单击配置只切换选择；启动请按 Enter、s 或点击启动操作。
鼠标需终端支持；全部功能也可只用键盘完成。`
	view := tview.NewTextView().SetText(text).SetScrollable(true)
	view.SetBorder(true).SetTitle(" 帮助 · Esc 关闭 ")
	button := lightButton("关闭 (Esc)").SetSelectedFunc(u.closeOverlay)
	layout := tview.NewFlex().SetDirection(tview.FlexRow).AddItem(view, 0, 1, true).AddItem(button, 1, 0, false)
	layout.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyEscape:
			u.closeOverlay()
			return nil
		case tcell.KeyTab, tcell.KeyBacktab:
			if view.HasFocus() {
				u.app.SetFocus(button)
			} else {
				u.app.SetFocus(view)
			}
			return nil
		}
		return event
	})
	u.showOverlay("help", layout)
}

func (u *ui) quit() {
	if u.busy {
		u.confirm("后台操作尚未完成，确定退出？\n\n操作可能未完成，退出不会回滚已写入的数据。\n运行中的服务不会停止。", u.stop)
		return
	}
	u.stop()
}

func (u *ui) stop() {
	u.once.Do(func() { close(u.done) })
	u.app.Stop()
}

// wheelNavigation follows selection so List.Draw does not undo wheel offsets.
// Moving the wheel never invokes a list entry's selected/action callback.
func wheelNavigation(list *tview.List) {
	list.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		if !list.InRect(event.Position()) || (action != tview.MouseScrollUp && action != tview.MouseScrollDown) {
			return action, event
		}
		if count := list.GetItemCount(); count > 0 {
			index := list.GetCurrentItem()
			if action == tview.MouseScrollDown && index < count-1 {
				index++
			} else if action == tview.MouseScrollUp && index > 0 {
				index--
			}
			list.SetCurrentItem(index)
		}
		return tview.MouseConsumed, nil
	})
}

func escape(value string) string { return tview.Escape(value) }
func empty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
func secret(value string) string {
	if value == "" {
		return "未设置"
	}
	return "********"
}
func statusText(status service.Status) string {
	if !status.Installed {
		return "未安装服务"
	}
	if status.Running {
		return fmt.Sprintf("运行中 · PID %d", status.PID)
	}
	return "已停止"
}
