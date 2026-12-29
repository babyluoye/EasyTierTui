package tui

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"github.com/easytier/easytier-tui/internal/config"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// profileEditor builds an editor without owning the application's lifecycle.
// A successful save callback may navigate away; a failed save leaves the draft
// intact. In particular, saving never implicitly invokes cancel.
func profileEditor(profile config.Profile, editing bool, save func(config.Profile) error, cancel func()) tview.Primitive {
	form := &profileEditorForm{Form: tview.NewForm(), editing: editing}
	form.SetItemPadding(0).SetButtonsAlign(tview.AlignLeft)
	form.SetBorder(true).SetBorderPadding(0, 0, 1, 1)
	if editing {
		form.SetTitle(" 编辑配置（名称只读） ")
	} else {
		form.SetTitle(" 新建配置 ")
	}

	// Width zero lets tview size and horizontally scroll each field. Do not
	// truncate strings by byte length: passwords, names and arguments may be
	// Unicode, and the complete original value must remain editable.
	values := []struct{ label, text string }{
		{"配置名称", profile.Name},
		{"网络名称", profile.NetworkName},
		{"网络密码", profile.NetworkSecret},
		{"IPv4", profile.IPv4},
		{"主机名称", profile.Hostname},
		{"实例名称", profile.InstanceName},
		{"虚拟网卡", profile.DevName},
		{"MTU", profile.MTU},
		{"监听地址", strings.Join(profile.Listeners, ", ")},
		{"对等节点", strings.Join(profile.Peers, ", ")},
		{"附加参数", formatArgs(profile.ExtraArgs)},
	}
	fields := make([]*tview.InputField, len(values))
	for i, value := range values {
		field := tview.NewInputField().SetLabel(value.label).SetText(value.text).SetFieldWidth(0)
		fields[i] = field
		form.AddFormItem(field)
	}
	fields[0].SetDisabled(editing)
	fields[2].SetMaskCharacter('*')
	if editing {
		form.SetFocus(1)
	}

	errorText := tview.NewTextView().SetDynamicColors(true).SetWrap(true).SetWordWrap(true)
	errorText.SetTextColor(tcell.ColorRed)
	showError := func(err error) {
		// Errors can contain user-controlled text (including tview color and
		// region markup). Never interpret that text as formatting instructions.
		errorText.SetText(tview.Escape("保存失败：" + err.Error())).ScrollToBeginning()
	}
	doSave := func() {
		candidate := profile // Preserve timestamps and any non-editable metadata.
		if !editing {
			candidate.Name = fields[0].GetText()
		}
		candidate.NetworkName = fields[1].GetText()
		candidate.NetworkSecret = fields[2].GetText() // Spaces are significant.
		candidate.IPv4 = strings.TrimSpace(fields[3].GetText())
		candidate.Hostname = fields[4].GetText()
		candidate.InstanceName = fields[5].GetText()
		candidate.DevName = fields[6].GetText()
		candidate.MTU = strings.TrimSpace(fields[7].GetText())
		candidate.Listeners = splitEditorEndpoints(fields[8].GetText())
		candidate.Peers = splitEditorEndpoints(fields[9].GetText())
		var err error
		candidate.ExtraArgs, err = parseArgs(fields[10].GetText())
		if err != nil {
			showError(fmt.Errorf("附加参数：%w", err))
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
	form.AddButton("保存", doSave).AddButton("取消", doCancel)
	form.SetCancelFunc(doCancel)

	capture := func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyCtrlS:
			doSave()
			return nil
		case tcell.KeyEscape:
			doCancel()
			return nil
		}
		return event // Keep native Tab, Shift+Tab, Enter and text editing.
	}
	// tview dispatches keys directly to the focused child, not necessarily the
	// layout/form. Capture at every input and button, especially Escape, which
	// otherwise may be consumed by the focused widget before reaching the form.
	for _, field := range fields {
		field.SetInputCapture(capture)
	}
	for i := 0; i < form.GetButtonCount(); i++ {
		form.GetButton(i).SetInputCapture(capture)
	}
	form.SetInputCapture(capture)

	help := tview.NewTextView().SetWrap(true)
	help.SetText("Ctrl+S 保存 · Esc 取消 · Tab/Shift+Tab 切换 · 滚轮滚动\n监听/节点用逗号分隔；参数支持单双引号和反斜杠，不执行 shell。")
	layout := tview.NewFlex().SetDirection(tview.FlexRow)
	if editing {
		info := tview.NewTextView().SetWrap(true)
		info.SetText("已安装服务：保存后需更新服务定义并重启，修改才会生效；不会自动重启。")
		layout.AddItem(info, 2, 0, false)
	}
	layout.AddItem(form, 0, 1, true).
		AddItem(errorText, 2, 0, false).
		AddItem(help, 2, 0, false)
	layout.SetInputCapture(capture)
	return layout
}

// profileEditorForm keeps tview's native focus-following vertical scrolling and
// additionally makes the wheel usable on small terminals. Wheel movement moves
// focus one field/button, without wrapping or selecting the read-only name.
type profileEditorForm struct {
	*tview.Form
	editing bool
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
			first := 0
			if f.editing {
				first = 1
			}
			if index < first {
				index = first
			} else if action == tview.MouseScrollUp {
				index--
			} else {
				index++
			}
			last := f.GetFormItemCount() + f.GetButtonCount() - 1
			if index < first {
				index = first
			}
			if index > last {
				index = last
			}
			f.SetFocus(index)
			f.Focus(setFocus)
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

func validateEditorProfile(profile config.Profile) error {
	if err := config.Validate(profile); err != nil {
		return fmt.Errorf("配置无效：%w", err)
	}
	for _, field := range []struct{ label, value string }{
		{"网络名称", profile.NetworkName}, {"网络密码", profile.NetworkSecret},
		{"IPv4", profile.IPv4}, {"主机名称", profile.Hostname},
		{"实例名称", profile.InstanceName}, {"虚拟网卡", profile.DevName}, {"MTU", profile.MTU},
	} {
		if strings.ContainsFunc(field.value, unicode.IsControl) {
			return fmt.Errorf("%s不能包含换行或控制字符", field.label)
		}
	}
	for _, values := range [][]string{profile.Listeners, profile.Peers, profile.ExtraArgs} {
		for _, value := range values {
			if strings.ContainsFunc(value, unicode.IsControl) {
				return fmt.Errorf("监听地址、对等节点和附加参数不能包含控制字符")
			}
		}
	}
	if profile.IPv4 != "" {
		addr, err := netip.ParseAddr(profile.IPv4)
		valid := err == nil && addr.Is4()
		if prefix, err := netip.ParsePrefix(profile.IPv4); err == nil {
			valid = prefix.Addr().Is4()
		}
		if !valid {
			return fmt.Errorf("IPv4 必须是有效的 IPv4 地址或 CIDR（如 10.0.0.1/24）")
		}
	}
	if profile.MTU != "" {
		mtu, err := strconv.Atoi(profile.MTU)
		if err != nil || mtu < 1 || mtu > 65535 {
			return fmt.Errorf("MTU 必须是 1–65535 之间的整数，或留空使用默认值")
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
