package tui

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/easytier/easytier-tui/internal/config"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// profileEditor builds an editor without owning the application's lifecycle.
// A successful save callback may navigate away; a failed save leaves the draft
// intact. In particular, saving never implicitly invokes cancel.
func profileEditor(profile config.Profile, editing bool, save func(config.Profile) error, cancel func()) tview.Primitive {
	form := &profileEditorForm{Form: lightForm(), editing: editing}
	form.SetItemPadding(0).SetButtonsAlign(tview.AlignLeft)
	form.SetBorder(true).SetBorderPadding(0, 0, 1, 1)
	if editing {
		form.SetTitle(" 编辑配置（名称只读） ")
	} else {
		form.SetTitle(" 新建配置 ")
		if profile.Name == "" {
			profile.Name = newEditorProfileName()
		}
	}

	// Keep all widgets alive while advanced settings are hidden. Saving reads
	// these widgets, not just the items currently attached to the form.
	input := func(label, text string) *tview.InputField {
		return tview.NewInputField().SetLabel(label).SetText(text).SetFieldWidth(0)
	}
	network := input("网络名称", profile.NetworkName)
	secret := input("网络密码", profile.NetworkSecret).SetMaskCharacter('*')
	dhcp := &profileEditorCheckbox{tview.NewCheckbox().SetLabel("DHCP").SetChecked(profile.DHCP)}
	ipv4 := input("IPv4", profile.IPv4)
	ipv4.SetDisabled(profile.DHCP)
	hostname := input("主机名称", profile.Hostname)
	peers := input("主节点", strings.Join(profile.Peers, ", "))
	basic := []tview.FormItem{network, secret, dhcp, ipv4, hostname, peers}
	name := input("配置名称", profile.Name)
	name.SetDisabled(editing)
	instance := input("实例名称", profile.InstanceName)
	device := input("虚拟网卡", profile.DevName)
	mtu := input("MTU", profile.MTU)
	listeners := input("监听地址", strings.Join(profile.Listeners, ", "))
	args := input("附加参数", formatArgs(profile.ExtraArgs))
	advanced := []tview.FormItem{name, instance, device, mtu, listeners, args}
	for _, item := range basic {
		form.AddFormItem(item)
	}

	metadata := tview.NewTextView().SetDynamicColors(true).SetWrap(true).SetTextColor(themeMuted)
	nameHint := "可修改"
	if editing {
		nameHint = "只读"
	}
	updateMetadata := func() {
		metadata.SetText(tview.Escape("配置名称：" + name.GetText() + "（高级设置中" + nameHint + "）"))
	}
	name.SetChangedFunc(func(string) { updateMetadata() })
	updateMetadata()

	setAdvanced := func(expanded bool) {
		if form.expanded == expanded {
			return
		}
		// Blur before detaching so hidden widgets cannot retain focus.
		for _, item := range advanced {
			item.Blur()
		}
		if expanded {
			for _, item := range advanced {
				form.AddFormItem(item)
			}
			form.GetButton(2).SetLabel("收起高级设置")
		} else {
			for form.GetFormItemCount() > len(basic) {
				form.RemoveFormItem(len(basic))
			}
			form.GetButton(2).SetLabel("高级设置")
		}
		form.expanded = expanded
		// Keep the toggle focused after either mouse or keyboard activation.
		form.focusAt(form.GetFormItemCount() + 2)
	}
	dhcp.SetChangedFunc(func(checked bool) {
		// SetDisabled normally invokes the form's finished callback, even if
		// IPv4 isn't focused. Suppress that spurious navigation, then rebind.
		ipv4.SetFinishedFunc(nil)
		ipv4.SetDisabled(checked)
		form.focusAt(2)
	})

	errorText := tview.NewTextView().SetDynamicColors(true).SetWrap(true).SetWordWrap(true)
	errorText.SetTextColor(themeError)
	showError := func(err error) {
		errorText.SetText(tview.Escape("保存失败：" + err.Error())).ScrollToBeginning()
		if fieldErr, ok := err.(*editorFieldError); ok {
			if fieldErr.index >= len(basic) {
				setAdvanced(true)
			}
			form.focusAt(fieldErr.index)
		}
	}
	doSave := func() {
		candidate := profile // Preserve timestamps and any non-editable metadata.
		if !editing {
			candidate.Name = name.GetText()
		}
		candidate.NetworkName = network.GetText()
		candidate.NetworkSecret = secret.GetText() // Spaces are significant.
		candidate.DHCP = dhcp.IsChecked()
		candidate.IPv4 = strings.TrimSpace(ipv4.GetText())
		candidate.Hostname = hostname.GetText()
		candidate.Peers = splitEditorEndpoints(peers.GetText())
		candidate.InstanceName = instance.GetText()
		candidate.DevName = device.GetText()
		candidate.MTU = strings.TrimSpace(mtu.GetText())
		candidate.Listeners = splitEditorEndpoints(listeners.GetText())
		var err error
		candidate.ExtraArgs, err = parseArgs(args.GetText())
		if err != nil {
			showError(&editorFieldError{11, fmt.Errorf("附加参数：%w", err)})
			return
		}
		if err := validateEditorProfile(candidate); err != nil {
			showError(err)
			return
		}
		if save == nil {
			showError(fmt.Errorf("未设置保存操作"))
			return
		}
		errorText.SetText("")
		if err := save(candidate); err != nil {
			showError(err)
		}
	}
	doCancel := func() {
		if cancel != nil {
			cancel()
		}
	}
	form.AddButton("保存", doSave).AddButton("取消", doCancel).
		AddButton("高级设置", func() { setAdvanced(!form.expanded) })
	form.SetCancelFunc(doCancel)

	capture := func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyCtrlS:
			doSave()
			return nil
		case tcell.KeyEscape:
			doCancel()
			return nil
		case tcell.KeyTab, tcell.KeyBacktab:
			// Clicking read-only notes can focus their TextView. Re-enter
			// the form instead of trapping keyboard navigation on that text.
			if !form.HasFocus() {
				index := 0
				if event.Key() == tcell.KeyBacktab {
					index = form.GetFormItemCount() + form.GetButtonCount() - 1
				}
				form.focusAt(index)
				return nil
			}
		}
		return event // Keep native Tab, Shift+Tab, Enter and text editing.
	}
	// Child dispatch bypasses captures on the parent. Include hidden widgets
	// now, so reopening advanced settings never drops keyboard shortcuts.
	for _, item := range append(basic, advanced...) {
		switch field := item.(type) {
		case *tview.InputField:
			field.SetInputCapture(capture)
		case *profileEditorCheckbox:
			field.SetInputCapture(capture)
		}
	}
	for i := 0; i < form.GetButtonCount(); i++ {
		form.GetButton(i).SetInputCapture(capture)
	}
	form.SetInputCapture(capture)

	help := tview.NewTextView().SetWrap(true).SetTextColor(themeMuted)
	help.SetText("Ctrl+S 保存 · Esc 取消 · Tab/Shift+Tab 切换 · 滚轮滚动\n主节点接受逗号分隔的 tcp://... 地址；DHCP 忽略手动 IPv4。高级参数支持引号和反斜杠，不执行 shell。")
	layout := tview.NewFlex().SetDirection(tview.FlexRow)
	if editing {
		info := tview.NewTextView().SetWrap(true).SetTextColor(themeMuted)
		info.SetText("已安装服务：保存后需更新服务定义并重启，修改才会生效；不会自动重启。")
		layout.AddItem(info, 2, 0, false)
	}
	layout.AddItem(metadata, 1, 0, false).
		AddItem(form, 0, 1, true).
		AddItem(errorText, 2, 0, false).
		AddItem(help, 2, 0, false)
	layout.SetInputCapture(capture)
	return layout
}

var editorNameNanos atomic.Int64

// newEditorProfileName uses nanosecond-resolution UTC IDs, monotonic within
// this process even when the wall clock repeats or moves backwards.
func newEditorProfileName() string {
	for {
		previous := editorNameNanos.Load()
		next := time.Now().UTC().UnixNano()
		if next <= previous {
			next = previous + 1
		}
		if editorNameNanos.CompareAndSwap(previous, next) {
			return "profile-" + time.Unix(0, next).UTC().Format("20060102T150405.000000000Z")
		}
	}
}

// profileEditorCheckbox reapplies the light focus style after Form.Draw sets
// shared field colors (which otherwise restore tview's inverse/dark checkbox).
type profileEditorCheckbox struct{ *tview.Checkbox }

// SetFormAttributes preserves the light focus style after shared form colors.
func (c *profileEditorCheckbox) SetFormAttributes(labelWidth int, labelColor, bgColor, fieldTextColor, fieldBgColor tcell.Color) tview.FormItem {
	c.Checkbox.SetFormAttributes(labelWidth, labelColor, bgColor, fieldTextColor, fieldBgColor)
	c.SetActivatedStyle(lightSelectedStyle())
	return c
}

// profileEditorForm keeps tview's native focus-following vertical scrolling and
// adds bounded wheel navigation, skipping disabled fields in either direction.
// The saved delegate lets dynamic sections resynchronize application focus.
type profileEditorForm struct {
	*tview.Form
	editing  bool
	expanded bool
	delegate func(tview.Primitive)
}

// Focus remembers the application's focus delegate for dynamic form changes.
func (f *profileEditorForm) Focus(delegate func(tview.Primitive)) {
	f.delegate = delegate
	f.Form.Focus(delegate)
}

func (f *profileEditorForm) focusAt(index int) {
	f.Form.SetFocus(index)
	if f.delegate != nil {
		f.Focus(f.delegate)
	}
}

func (f *profileEditorForm) disabled(index int) bool {
	if index >= f.GetFormItemCount() {
		return false // Collapsed advanced indices now refer to buttons.
	}
	return (index == 3 && f.GetFormItem(2).(*profileEditorCheckbox).IsChecked()) ||
		(index == 6 && f.editing)
}

// MouseHandler adds bounded wheel navigation while preserving native clicks.
func (f *profileEditorForm) MouseHandler() func(tview.MouseAction, *tcell.EventMouse, func(tview.Primitive)) (bool, tview.Primitive) {
	native := f.Form.MouseHandler()
	return func(action tview.MouseAction, event *tcell.EventMouse, setFocus func(tview.Primitive)) (bool, tview.Primitive) {
		if (action == tview.MouseScrollUp || action == tview.MouseScrollDown) && f.InRect(event.Position()) {
			item, button := f.GetFocusedItemIndex()
			index := item
			if button >= 0 {
				index = f.GetFormItemCount() + button
			}
			step := 1
			if action == tview.MouseScrollUp {
				step = -1
			}
			last := f.GetFormItemCount() + f.GetButtonCount() - 1
			next := max(0, min(last, index+step))
			for next > 0 && next < last && f.disabled(next) {
				next += step
			}
			f.delegate = setFocus
			f.focusAt(next)
			return true, nil
		}
		return native(action, event, setFocus)
	}
}

// splitEditorEndpoints deliberately splits only on commas, not whitespace or
// shell syntax. Empty entries from a trailing/repeated comma are ignored.
func splitEditorEndpoints(text string) []string {
	var endpoints []string
	for _, part := range strings.Split(text, ",") {
		if endpoint := strings.TrimSpace(part); endpoint != "" {
			endpoints = append(endpoints, endpoint)
		}
	}
	return endpoints
}

type editorFieldError struct {
	index int
	err   error
}

func (e *editorFieldError) Error() string { return e.err.Error() }
func (e *editorFieldError) Unwrap() error { return e.err }

func validateEditorProfile(profile config.Profile) error {
	if err := config.Validate(config.Profile{Name: profile.Name}); err != nil {
		return &editorFieldError{6, fmt.Errorf("配置无效：%w", err)}
	}
	for _, field := range []struct {
		index        int
		label, value string
	}{
		{0, "网络名称", profile.NetworkName}, {1, "网络密码", profile.NetworkSecret},
		{3, "IPv4", profile.IPv4}, {4, "主机名称", profile.Hostname},
		{7, "实例名称", profile.InstanceName}, {8, "虚拟网卡", profile.DevName}, {9, "MTU", profile.MTU},
	} {
		if strings.ContainsFunc(field.value, unicode.IsControl) {
			return &editorFieldError{field.index, fmt.Errorf("%s不能包含换行或控制字符", field.label)}
		}
	}
	for _, field := range []struct {
		index  int
		label  string
		values []string
	}{
		{10, "监听地址", profile.Listeners}, {5, "主节点", profile.Peers}, {11, "附加参数", profile.ExtraArgs},
	} {
		for _, value := range field.values {
			if strings.ContainsFunc(value, unicode.IsControl) {
				return &editorFieldError{field.index, fmt.Errorf("%s不能包含控制字符", field.label)}
			}
		}
	}
	if !profile.DHCP && profile.IPv4 != "" {
		addr, err := netip.ParseAddr(profile.IPv4)
		valid := err == nil && addr.Is4()
		if prefix, err := netip.ParsePrefix(profile.IPv4); err == nil {
			valid = prefix.Addr().Is4()
		}
		if !valid {
			return &editorFieldError{3, fmt.Errorf("IPv4 必须是有效的 IPv4 地址或 CIDR（如 10.0.0.1/24）")}
		}
	}
	if profile.MTU != "" {
		mtu, err := strconv.Atoi(profile.MTU)
		if err != nil || mtu < 1 || mtu > 65535 {
			return &editorFieldError{9, fmt.Errorf("MTU 必须是 1–65535 之间的整数，或留空使用默认值")}
		}
	}
	return nil
}

// formatArgs emits the quoting syntax accepted by parseArgs. Quoting every
// argument avoids ambiguity around whitespace, empty values and metacharacters.
// This is an editor representation, not a command to pass to a shell.
func formatArgs(args []string) string {
	quoted := make([]string, len(args))
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	for i, arg := range args {
		quoted[i] = `"` + escape.Replace(arg) + `"`
	}
	return strings.Join(quoted, " ")
}

// parseArgs implements a small, shell-like tokenizer, never a shell evaluator.
// Unicode whitespace separates arguments outside quotes. Adjacent quoted and
// unquoted fragments concatenate. Single quotes preserve everything literally;
// outside single quotes, a backslash escapes the next rune (also inside double
// quotes). Empty quoted arguments are significant. No expansions, substitutions,
// comments, operators or globbing are performed.
func parseArgs(text string) ([]string, error) {
	var args []string
	var arg strings.Builder
	var quote rune
	started, escaped := false, false
	for _, r := range text {
		switch {
		case escaped:
			arg.WriteRune(r)
			escaped = false
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				arg.WriteRune(r)
			}
		case r == '\\':
			started, escaped = true, true
		case quote == '"':
			if r == '"' {
				quote = 0
			} else {
				arg.WriteRune(r)
			}
		case r == '\'' || r == '"':
			started, quote = true, r
		case unicode.IsSpace(r):
			if started {
				args = append(args, arg.String())
				arg.Reset()
				started = false
			}
		default:
			started = true
			arg.WriteRune(r)
		}
	}
	if escaped {
		return nil, fmt.Errorf("末尾反斜杠缺少要转义的字符")
	}
	if quote != 0 {
		return nil, fmt.Errorf("引号未闭合")
	}
	if started {
		args = append(args, arg.String())
	}
	return args, nil
}
