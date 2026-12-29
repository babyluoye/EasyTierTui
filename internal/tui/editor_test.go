package tui

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/easytier/easytier-tui/internal/config"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name, text string
		want       []string
	}{
		{"empty", "", nil},
		{"whitespace", " \t\n\u3000", nil},
		{"plain", "--foo bar --x=y", []string{"--foo", "bar", "--x=y"}},
		{"quoted spaces", `--name "hello world" '你好 世界'`, []string{"--name", "hello world", "你好 世界"}},
		{"escaped spaces", `one\ two 三\ 四`, []string{"one two", "三 四"}},
		{"empty arguments", `"" '' x ""`, []string{"", "", "x", ""}},
		{"adjacent fragments", `ab" c"'d' ""tail head''`, []string{"ab cd", "tail", "head"}},
		{"double quote escapes", `"say \"你好\" and \\ goodbye"`, []string{`say "你好" and \ goodbye`}},
		{"single quote literals", `'C:\目录\file "quoted"'`, []string{`C:\目录\file "quoted"`}},
		{"escaped quotes", `a\"b c\'d`, []string{`a"b`, `c'd`}},
		{"unicode whitespace", "一\u2003二\u3000\"三\u3000四\"", []string{"一", "二", "三\u3000四"}},
		{"commas are not separators", `--foo a,b "c, d"`, []string{"--foo", "a,b", "c, d"}},
		{"no shell evaluation", "$(id) `whoami` $HOME *.go ; | && #x", []string{"$(id)", "`whoami`", "$HOME", "*.go", ";", "|", "&&", "#x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(tt.text)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseArgs(%q) = %#v, %v; want %#v", tt.text, got, err, tt.want)
			}
		})
	}
}

func TestParseArgsRejectsIncompleteInput(t *testing.T) {
	for _, text := range []string{`"`, `'`, `ok "unfinished`, `ok 'unfinished`, `ok \`, `"trailing\`} {
		t.Run(text, func(t *testing.T) {
			got, err := parseArgs(text)
			if err == nil || got != nil {
				t.Fatalf("parseArgs(%q) = %#v, %v; want nil and error", text, got, err)
			}
		})
	}
}

func TestFormatArgsRoundTrip(t *testing.T) {
	for i, args := range [][]string{
		nil, {}, {""}, {"", "", ""}, {"plain", "--key=value", "a,b"},
		{"spaces here", " leading", "trailing ", "两个 参数", "🙂e\u0301"},
		{`'`, `"`, `\`, `\\`, `a\"b`, `a'"\ b`, `C:\目录\文件`},
		{"\t", "\n", "\r", "\u3000", "\x00"},
		{"$(echo nope)", "`id`", "$HOME", "*", ";", "[red]"},
		{strings.Repeat("汉字🙂\\\" ", 2048)},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			formatted := formatArgs(args)
			got, err := parseArgs(formatted)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(args) {
				t.Fatalf("argument count: got %d, want %d", len(got), len(args))
			}
			for j := range args {
				if got[j] != args[j] {
					t.Fatalf("argument %d = %q, want %q", j, got[j], args[j])
				}
			}
		})
	}
}

func FuzzEditorArgsRoundTrip(f *testing.F) {
	f.Add("", "")
	f.Add("你好 世界", `quote"slash\'`)
	f.Add("\t\r\n", "🙂\u3000")
	f.Fuzz(func(t *testing.T, a, b string) {
		if !utf8.ValidString(a) || !utf8.ValidString(b) {
			t.Skip("terminal inputs are Unicode text")
		}
		want := []string{a, b, ""}
		got, err := parseArgs(formatArgs(want))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip = %#v, %v; want %#v", got, err, want)
		}
	})
}

func TestSplitEditorEndpoints(t *testing.T) {
	got := splitEditorEndpoints(" , tcp://0.0.0.0:11010, udp://[::]:11010 ,, endpoint with spaces, ")
	want := []string{"tcp://0.0.0.0:11010", "udp://[::]:11010", "endpoint with spaces"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("split = %#v, want %#v", got, want)
	}
	if got := splitEditorEndpoints(" , , "); got != nil {
		t.Fatalf("blank endpoints = %#v", got)
	}
}

func editorTestParts(t *testing.T, primitive tview.Primitive) (*tview.Flex, *profileEditorForm, *tview.TextView) {
	t.Helper()
	layout, ok := primitive.(*tview.Flex)
	if !ok {
		t.Fatalf("editor layout type = %T", primitive)
	}
	form, ok := layout.GetItem(layout.GetItemCount() - 3).(*profileEditorForm)
	if !ok {
		t.Fatal("missing scrolling form")
	}
	errorText, ok := layout.GetItem(layout.GetItemCount() - 2).(*tview.TextView)
	if !ok {
		t.Fatal("missing inline error text")
	}
	return layout, form, errorText
}

func editorTestField(form *profileEditorForm, index int) *tview.InputField {
	if index >= 6 && !form.expanded {
		form.GetButton(2).InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), func(tview.Primitive) {})
	}
	return form.GetFormItem(index).(*tview.InputField)
}

func editorTestKey(app *tview.Application, key tcell.Key) {
	app.GetFocus().InputHandler()(tcell.NewEventKey(key, 0, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
}

func editorTestScreen(t *testing.T, width, height int) tcell.SimulationScreen {
	t.Helper()
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	screen.SetSize(width, height)
	t.Cleanup(screen.Fini)
	return screen
}

func TestProfileEditorFieldsAndSave(t *testing.T) {
	var saved config.Profile
	saves, cancels := 0, 0
	primitive := profileEditor(config.Profile{CreatedAt: "created", UpdatedAt: "updated"}, false, func(p config.Profile) error {
		saved = p
		saves++
		return nil
	}, func() { cancels++ })
	_, form, errorText := editorTestParts(t, primitive)
	if form.GetFormItemCount() != 6 || form.GetButtonCount() != 3 {
		t.Fatalf("field/button counts = %d/%d", form.GetFormItemCount(), form.GetButtonCount())
	}
	if form.GetButton(0).GetLabel() != "保存" || form.GetButton(1).GetLabel() != "取消" {
		t.Fatal("missing Chinese save/cancel buttons")
	}
	values := map[int]string{
		6: "home-1", 0: "中文 网络", 1: " 密码🙂 ", 3: " 10.1.2.3/24 ", 4: "主机🙂", 7: "实例-一", 8: "tun-home", 9: " 1400 ",
		10: "tcp://0.0.0.0:11010, udp://[::]:11010,", 5: " tcp://example.org:11010 , , wss://example.org/path ",
		11: `--name "hello 世界" --empty "" --path 'C:\目录\file'`,
	}
	for i, value := range values {
		editorTestField(form, i).SetText(value)
	}
	app := tview.NewApplication().SetRoot(primitive, true)
	editorTestKey(app, tcell.KeyCtrlS)
	want := config.Profile{
		Name: "home-1", NetworkName: "中文 网络", NetworkSecret: " 密码🙂 ", IPv4: "10.1.2.3/24",
		Hostname: "主机🙂", InstanceName: "实例-一", DevName: "tun-home", MTU: "1400",
		Listeners: []string{"tcp://0.0.0.0:11010", "udp://[::]:11010"},
		Peers:     []string{"tcp://example.org:11010", "wss://example.org/path"},
		ExtraArgs: []string{"--name", "hello 世界", "--empty", "", "--path", `C:\目录\file`},
		CreatedAt: "created", UpdatedAt: "updated",
	}
	if saves != 1 || cancels != 0 || !reflect.DeepEqual(saved, want) {
		t.Fatalf("saves/cancels=%d/%d, saved=%#v; want %#v", saves, cancels, saved, want)
	}
	if text := errorText.GetText(false); text != "" {
		t.Fatalf("unexpected error: %s", text)
	}
}

func TestProfileEditorEditingReadOnlyNameAndRoundTrip(t *testing.T) {
	original := config.Profile{
		Name: "existing", NetworkName: strings.Repeat("网络🙂", 100), NetworkSecret: "secret",
		ExtraArgs: []string{"", "quoted space", `a'"\b`, "中文🙂"},
		Listeners: []string{"tcp://[::]:1234"}, Peers: []string{"udp://peer:1234"}, CreatedAt: "created",
	}
	var saved config.Profile
	primitive := profileEditor(original, true, func(p config.Profile) error { saved = p; return nil }, nil)
	layout, form, _ := editorTestParts(t, primitive)
	info := layout.GetItem(0).(*tview.TextView).GetText(false)
	if !strings.Contains(info, "更新服务") || !strings.Contains(info, "重启") || !strings.Contains(info, "不会自动") {
		t.Fatalf("missing installed-service instructions: %s", info)
	}
	app := tview.NewApplication().SetRoot(primitive, true)
	if app.GetFocus() != form.GetFormItem(0) {
		t.Fatal("editing must initially focus the network name")
	}
	// Even programmatic text changes cannot rename a profile in editing mode.
	name := editorTestField(form, 6)
	name.InputHandler()(tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone), func(tview.Primitive) {})
	if name.GetText() != original.Name {
		t.Fatal("disabled name accepted keyboard input")
	}
	name.SetText("attempted-rename")
	editorTestKey(app, tcell.KeyCtrlS)
	if !reflect.DeepEqual(saved, original) {
		t.Fatalf("editing round trip = %#v; want %#v", saved, original)
	}
	saved.ExtraArgs[0] = "changed"
	saved.Listeners[0] = "changed"
	if original.ExtraArgs[0] != "" || original.Listeners[0] != "tcp://[::]:1234" {
		t.Fatal("saved slices alias the original profile")
	}
}

func TestProfileEditorSaveFailureStaysOpenAndEscapesError(t *testing.T) {
	const failure = `[red]冲突[white] ["region"]`
	saves, cancels := 0, 0
	primitive := profileEditor(config.Profile{Name: "home"}, false, func(config.Profile) error {
		saves++
		if saves == 1 {
			return errors.New(failure)
		}
		return nil
	}, func() { cancels++ })
	_, form, errorText := editorTestParts(t, primitive)
	app := tview.NewApplication().SetRoot(primitive, true)
	editorTestField(form, 0).SetText("未丢失的草稿🙂")
	app.SetFocus(form.GetButton(0))
	editorTestKey(app, tcell.KeyEnter)
	if got := errorText.GetText(false); got != tview.Escape("保存失败："+failure) {
		t.Fatalf("inline error = %q", got)
	}
	if cancels != 0 || saves != 1 || app.GetFocus() != form.GetButton(0) || editorTestField(form, 0).GetText() != "未丢失的草稿🙂" {
		t.Fatal("failed save closed the form, moved focus, or discarded the draft")
	}
	editorTestKey(app, tcell.KeyCtrlS)
	if saves != 2 || cancels != 0 || errorText.GetText(false) != "" {
		t.Fatal("save retry did not clear the error")
	}
}

func TestProfileEditorValidation(t *testing.T) {
	for _, tt := range []struct {
		name  string
		index int
		value string
	}{
		{"config name required", 6, ""}, {"unsafe name", 6, "../bad"},
		{"name length", 6, strings.Repeat("a", 65)}, {"IPv4", 3, "not-an-ip"},
		{"IPv6 is not IPv4", 3, "::1"}, {"MTU text", 9, "many"}, {"MTU zero", 9, "0"}, {"MTU too large", 9, "65536"},
		{"unclosed arguments", 11, `--x "oops`}, {"newline argument", 11, "'line\nbreak'"},
		{"secret controls", 1, "do-not-display\x00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			primitive := profileEditor(config.Profile{Name: "valid"}, false, func(config.Profile) error { calls++; return nil }, nil)
			_, form, errorText := editorTestParts(t, primitive)
			editorTestField(form, tt.index).SetText(tt.value)
			if tt.index >= 6 {
				form.GetButton(2).InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), func(tview.Primitive) {})
			}
			app := tview.NewApplication().SetRoot(primitive, true)
			editorTestKey(app, tcell.KeyCtrlS)
			if calls != 0 || errorText.GetText(false) == "" {
				t.Fatalf("invalid draft reached save or lacked inline error: calls=%d, error=%q", calls, errorText.GetText(false))
			}
			if !form.expanded && tt.index >= 6 {
				t.Fatal("advanced validation error did not expand settings")
			}
			if app.GetFocus() != form.GetFormItem(tt.index) {
				t.Fatalf("validation did not focus field %d", tt.index)
			}
			if strings.Contains(errorText.GetText(false), "do-not-display") {
				t.Fatal("error disclosed the password")
			}
		})
	}
	for _, profile := range []config.Profile{
		{Name: "ok"}, {Name: "ok", IPv4: "10.0.0.1", MTU: "1"},
		{Name: "ok", DHCP: true, IPv4: "ignored-invalid-manual-address"},
		{Name: "ok", IPv4: "10.0.0.1/32", MTU: "65535", Hostname: "中文🙂", ExtraArgs: []string{""}},
	} {
		if err := validateEditorProfile(profile); err != nil {
			t.Fatalf("reasonable profile rejected: %v", err)
		}
	}
}

func TestProfileEditorKeyboardNavigationAndShortcuts(t *testing.T) {
	for _, editing := range []bool{false, true} {
		t.Run(fmt.Sprint(editing), func(t *testing.T) {
			saves, cancels := 0, 0
			primitive := profileEditor(config.Profile{Name: "valid"}, editing, func(config.Profile) error { saves++; return nil }, func() { cancels++ })
			_, form, _ := editorTestParts(t, primitive)
			app := tview.NewApplication().SetRoot(primitive, true)
			first := 0
			editorTestKey(app, tcell.KeyTab)
			if app.GetFocus() != form.GetFormItem(first+1) {
				t.Fatal("Tab did not move to the next field")
			}
			editorTestKey(app, tcell.KeyBacktab)
			if app.GetFocus() != form.GetFormItem(first) {
				t.Fatal("Shift+Tab did not move to the previous field")
			}
			editorTestKey(app, tcell.KeyBacktab)
			if app.GetFocus() != form.GetButton(2) {
				t.Fatal("Shift+Tab did not wrap to the advanced toggle")
			}
			editorTestKey(app, tcell.KeyTab)
			if app.GetFocus() != form.GetFormItem(first) {
				t.Fatal("Tab did not wrap to the first editable field")
			}
			// Expand using only the keyboard, then exercise every child.
			app.SetFocus(form.GetButton(2))
			editorTestKey(app, tcell.KeyEnter)
			if !form.expanded || form.GetFormItemCount() != 12 {
				t.Fatal("keyboard advanced toggle did not expand all fields")
			}
			// Exercise focused-child dispatch: captures only on the parent do
			// not reliably handle these shortcuts in a real tview application.
			for i := first; i < form.GetFormItemCount()+form.GetButtonCount(); i++ {
				if editing && i == 6 {
					continue
				}
				var child tview.Primitive
				if i < form.GetFormItemCount() {
					child = form.GetFormItem(i)
				} else {
					child = form.GetButton(i - form.GetFormItemCount())
				}
				app.SetFocus(child)
				beforeSaves, beforeCancels := saves, cancels
				editorTestKey(app, tcell.KeyCtrlS)
				editorTestKey(app, tcell.KeyEscape)
				if saves != beforeSaves+1 || cancels != beforeCancels+1 {
					t.Fatalf("shortcuts failed/doubled for child %d: saves=%d cancels=%d", i, saves, cancels)
				}
			}
			app.SetFocus(form.GetButton(1))
			before := cancels
			editorTestKey(app, tcell.KeyEnter)
			if cancels != before+1 {
				t.Fatal("cancel button did not call cancel")
			}
		})
	}
}

func TestProfileEditorSmallScreenMouseAndPassword(t *testing.T) {
	saves, cancels := 0, 0
	primitive := profileEditor(config.Profile{Name: "valid", NetworkSecret: "机密Secret"}, true, func(config.Profile) error { saves++; return nil }, func() { cancels++ })
	layout, form, _ := editorTestParts(t, primitive)
	app := tview.NewApplication().SetRoot(primitive, true)
	setFocus := func(p tview.Primitive) { app.SetFocus(p) }
	screen := editorTestScreen(t, 32, 12)
	layout.SetRect(0, 0, 32, 12)
	app.SetFocus(form.GetFormItem(1))
	layout.Draw(screen)
	x, y, width, _ := editorTestField(form, 1).GetRect()
	// tview aligns all fields to the widest label, measured in terminal
	// cells, not bytes/runes. Inspect only the input area, not “网络密码”.
	labelWidth := 0
	for i := 0; i < form.GetFormItemCount(); i++ {
		if w := tview.TaggedStringWidth(form.GetFormItem(i).GetLabel()); w > labelWidth {
			labelWidth = w
		}
	}
	var row strings.Builder
	for col := x + labelWidth + 1; col < x+width; col++ {
		r, _, _, _ := screen.GetContent(col, y)
		row.WriteRune(r)
	}
	if strings.ContainsAny(row.String(), "机密Secret") || !strings.Contains(row.String(), "*") {
		t.Fatalf("password not masked: %q", row.String())
	}

	// Follow focus down through every field into the buttons on a small
	// terminal, ensuring the selected control stays inside the viewport.
	app.SetFocus(form.GetFormItem(0))
	for i := 0; i < form.GetFormItemCount()+form.GetButtonCount(); i++ {
		layout.Draw(screen)
		_, fy, _, fh := app.GetFocus().GetRect()
		_, top, _, height := form.GetInnerRect()
		if fy < top || fy+fh > top+height {
			t.Fatalf("focused control %d is outside the scrolled form: y=%d top=%d height=%d", i, fy, top, height)
		}
		if i < form.GetFormItemCount()+form.GetButtonCount()-1 {
			x, y, _, _ := form.GetInnerRect()
			consumed, _ := layout.MouseHandler()(tview.MouseScrollDown, tcell.NewEventMouse(x, y, tcell.WheelDown, tcell.ModNone), setFocus)
			if !consumed {
				t.Fatal("mouse wheel was not handled")
			}
		}
	}
	// Native mouse button handling must still work after wheel scrolling.
	for i := 0; i < 2; i++ {
		app.SetFocus(form.GetButton(i))
		layout.Draw(screen)
		x, y, _, _ := form.GetButton(i).GetRect()
		consumed, _ := layout.MouseHandler()(tview.MouseLeftClick, tcell.NewEventMouse(x+1, y, tcell.Button1, tcell.ModNone), setFocus)
		if !consumed {
			t.Fatal("button click was not handled")
		}
	}
	if saves != 1 || cancels != 1 {
		t.Fatalf("mouse save/cancel = %d/%d", saves, cancels)
	}
}

func TestProfileEditorBasicLayout(t *testing.T) {
	primitive := profileEditor(config.Profile{}, false, nil, nil)
	layout, form, _ := editorTestParts(t, primitive)
	want := []string{"网络名称", "网络密码", "DHCP", "IPv4", "主机名称", "主节点"}
	if form.expanded || form.GetFormItemCount() != len(want) {
		t.Fatal("advanced settings must start collapsed with exactly six basic items")
	}
	for i, label := range want {
		if got := form.GetFormItem(i).GetLabel(); got != label {
			t.Fatalf("basic field %d = %q; want %q", i, got, label)
		}
	}
	if _, ok := form.GetFormItem(2).(*profileEditorCheckbox); !ok {
		t.Fatal("DHCP is not a checkbox")
	}
	help := layout.GetItem(layout.GetItemCount() - 1).(*tview.TextView).GetText(false)
	if !strings.Contains(help, "主节点") || !strings.Contains(help, "逗号") || !strings.Contains(help, "tcp://") {
		t.Fatalf("missing main-node address instructions: %q", help)
	}
	editorTestField(form, 6) // Expand through the button, not by rebuilding fields.
	for i, label := range []string{"配置名称", "实例名称", "虚拟网卡", "MTU", "监听地址", "附加参数"} {
		if got := form.GetFormItem(i + 6).GetLabel(); got != label {
			t.Fatalf("advanced field %d = %q; want %q", i, got, label)
		}
	}
}

func TestProfileEditorGeneratedNamesAndCopy(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 128; i++ {
		// A copy has a blank Name but retains all other settings and metadata.
		draft := config.Profile{NetworkName: "copied", DHCP: true, IPv4: "manual", InstanceName: "kept", CreatedAt: "old", UpdatedAt: "old-update"}
		var saved config.Profile
		primitive := profileEditor(draft, false, func(p config.Profile) error { saved = p; return nil }, nil)
		layout, form, _ := editorTestParts(t, primitive)
		app := tview.NewApplication().SetRoot(primitive, true)
		editorTestKey(app, tcell.KeyCtrlS)
		if !strings.HasPrefix(saved.Name, "profile-") || len(saved.Name) > 64 || seen[saved.Name] {
			t.Fatalf("invalid or duplicate generated name %q", saved.Name)
		}
		if err := config.Validate(saved); err != nil {
			t.Fatalf("unsafe generated name: %v", err)
		}
		if _, err := time.Parse("20060102T150405.000000000Z", strings.TrimPrefix(saved.Name, "profile-")); err != nil {
			t.Fatalf("generated name lacks a nanosecond UTC timestamp: %v", err)
		}
		seen[saved.Name] = true
		draft.Name = saved.Name
		if !reflect.DeepEqual(saved, draft) || form.expanded {
			t.Fatalf("auto naming changed copied settings or opened advanced: %#v", saved)
		}
		metadata := layout.GetItem(layout.GetItemCount() - 4).(*tview.TextView).GetText(false)
		if !strings.Contains(metadata, saved.Name) || !strings.Contains(metadata, "高级设置") {
			t.Fatalf("generated name not visible as metadata: %q", metadata)
		}
		name := editorTestField(form, 6)
		name.SetText("custom-copy")
		editorTestKey(app, tcell.KeyCtrlS)
		if saved.Name != "custom-copy" {
			t.Fatal("advanced name did not override generated ID")
		}
		name.SetText(`[red]unsafe[white]`)
		metadata = layout.GetItem(layout.GetItemCount() - 4).(*tview.TextView).GetText(false)
		if !strings.Contains(metadata, tview.Escape(name.GetText())) {
			t.Fatalf("metadata interpreted user markup: %q", metadata)
		}
	}
}

func TestProfileEditorBasicOnlyPreservesHiddenAdvanced(t *testing.T) {
	for _, slices := range []bool{false, true} {
		original := config.Profile{
			Name: "existing", NetworkName: "before", NetworkSecret: " secret ",
			IPv4: "10.1.2.3/24", InstanceName: "instance", DevName: "tun-one", MTU: "1400",
			CreatedAt: "created", UpdatedAt: "updated",
		}
		if slices {
			original.Listeners = []string{"tcp://[::]:1234", "udp://[::]:1234"}
			original.ExtraArgs = []string{"", "with space", `a'"\b`}
			original.Peers = []string{"tcp://peer:1234"}
		}
		var saved config.Profile
		primitive := profileEditor(original, true, func(p config.Profile) error { saved = p; return nil }, nil)
		_, form, _ := editorTestParts(t, primitive)
		app := tview.NewApplication().SetRoot(primitive, true)
		editorTestField(form, 0).SetText("after")
		editorTestKey(app, tcell.KeyCtrlS)
		want := original
		want.NetworkName = "after"
		if form.expanded || !reflect.DeepEqual(saved, want) {
			t.Fatalf("basic-only edit changed hidden settings (slices=%v): got %#v; want %#v", slices, saved, want)
		}
	}
}

func TestProfileEditorAdvancedDraftAcrossToggles(t *testing.T) {
	var saved config.Profile
	primitive := profileEditor(config.Profile{}, false, func(p config.Profile) error { saved = p; return nil }, nil)
	layout, form, _ := editorTestParts(t, primitive)
	app := tview.NewApplication().SetRoot(primitive, true)
	fields := make([]*tview.InputField, 6)
	values := []string{"custom-name", "instance-new", "tun-new", "1300", "tcp://[::]:1234, udp://[::]:1234", `--name "with spaces" ""`}
	for i, value := range values {
		fields[i] = editorTestField(form, i+6)
		fields[i].SetText(value)
	}
	for i := 0; i < 4; i++ {
		app.SetFocus(form.GetButton(2))
		editorTestKey(app, tcell.KeyEnter)
		if app.GetFocus() != form.GetButton(2) {
			t.Fatal("keyboard section toggle lost application focus")
		}
		if form.expanded {
			for j, field := range fields {
				if form.GetFormItem(j+6) != field || field.GetText() != values[j] {
					t.Fatal("section toggle rebuilt or discarded a draft field")
				}
			}
		}
	}
	// Collapse with the mouse and save while advanced settings are hidden.
	screen := editorTestScreen(t, 100, 28)
	layout.SetRect(0, 0, 100, 28)
	layout.Draw(screen)
	x, y, _, _ := form.GetButton(2).GetRect()
	consumed, _ := layout.MouseHandler()(tview.MouseLeftClick, tcell.NewEventMouse(x+1, y, tcell.Button1, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
	if !consumed || form.expanded || form.GetFormItemCount() != 6 || app.GetFocus() != form.GetButton(2) {
		t.Fatal("mouse advanced toggle did not collapse and keep focus")
	}
	editorTestKey(app, tcell.KeyCtrlS)
	want := config.Profile{Name: values[0], InstanceName: values[1], DevName: values[2], MTU: values[3],
		Listeners: []string{"tcp://[::]:1234", "udp://[::]:1234"}, ExtraArgs: []string{"--name", "with spaces", ""}}
	if !reflect.DeepEqual(saved, want) {
		t.Fatalf("hidden advanced draft not saved: got %#v; want %#v", saved, want)
	}
}

func TestProfileEditorDHCPToggleAndPersistence(t *testing.T) {
	store := config.NewStore(t.TempDir())
	var saved config.Profile
	primitive := profileEditor(config.Profile{Name: "dhcp", IPv4: "10.2.3.4/24"}, true, func(p config.Profile) error {
		saved = p
		return store.Upsert(p)
	}, nil)
	layout, form, errorText := editorTestParts(t, primitive)
	app := tview.NewApplication().SetRoot(primitive, true)
	checkbox := form.GetFormItem(2).(*profileEditorCheckbox)
	ipv4 := editorTestField(form, 3)
	app.SetFocus(checkbox)
	editorTestKey(app, tcell.KeyEnter)
	if !checkbox.IsChecked() || app.GetFocus() != checkbox || ipv4.GetText() != "10.2.3.4/24" {
		t.Fatal("enabling DHCP lost focus or the prior manual address")
	}
	editorTestKey(app, tcell.KeyTab)
	if app.GetFocus() != form.GetFormItem(4) {
		t.Fatal("Tab did not skip the disabled IPv4")
	}
	editorTestKey(app, tcell.KeyBacktab)
	if app.GetFocus() != checkbox {
		t.Fatal("Shift+Tab did not skip disabled IPv4")
	}
	ipv4.InputHandler()(tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone), func(tview.Primitive) {})
	if ipv4.GetText() != "10.2.3.4/24" {
		t.Fatal("disabled IPv4 accepted input")
	}
	editorTestKey(app, tcell.KeyCtrlS)
	loaded, err := store.Load()
	if err != nil || len(loaded) != 1 || !loaded[0].DHCP || loaded[0].IPv4 != "10.2.3.4/24" {
		t.Fatalf("DHCP not persisted with retained manual IPv4: %#v, %v; UI error %q", loaded, err, errorText.GetText(false))
	}
	// Invalid manual addresses are ignored by DHCP, not erased from the draft.
	ipv4.SetText("not-an-ip")
	editorTestKey(app, tcell.KeyCtrlS)
	if !saved.DHCP || saved.IPv4 != "not-an-ip" || errorText.GetText(false) != "" {
		t.Fatal("DHCP validated or cleared the ignored manual IPv4")
	}
	// Mouse can toggle DHCP off; manual input becomes editable immediately.
	screen := editorTestScreen(t, 100, 24)
	layout.SetRect(0, 0, 100, 24)
	layout.Draw(screen)
	x, y, _, _ := checkbox.GetRect()
	labelWidth := 0
	for i := 0; i < form.GetFormItemCount(); i++ {
		labelWidth = max(labelWidth, tview.TaggedStringWidth(form.GetFormItem(i).GetLabel()))
	}
	consumed, _ := layout.MouseHandler()(tview.MouseLeftClick, tcell.NewEventMouse(x+labelWidth+1, y, tcell.Button1, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
	if !consumed || checkbox.IsChecked() {
		t.Fatal("mouse did not disable DHCP")
	}
	editorTestKey(app, tcell.KeyTab)
	if app.GetFocus() != ipv4 || ipv4.GetText() != "not-an-ip" {
		t.Fatal("IPv4 was not reenabled with the retained draft")
	}
	editorTestKey(app, tcell.KeyCtrlS)
	if errorText.GetText(false) == "" {
		t.Fatal("manual IPv4 validation not restored when DHCP disabled")
	}
	ipv4.SetText("") // Existing forwarding-only profiles remain supported.
	editorTestKey(app, tcell.KeyCtrlS)
	loaded, err = store.Load()
	if err != nil || len(loaded) != 1 || loaded[0].DHCP || loaded[0].IPv4 != "" {
		t.Fatalf("DHCP off / forwarding-only not persisted: %#v, %v", loaded, err)
	}
}

func TestProfileEditorSmallScreenNavigationWithDynamicFields(t *testing.T) {
	for _, editing := range []bool{false, true} {
		for _, expanded := range []bool{false, true} {
			for _, dhcp := range []bool{false, true} {
				t.Run(fmt.Sprintf("editing=%v/advanced=%v/dhcp=%v", editing, expanded, dhcp), func(t *testing.T) {
					primitive := profileEditor(config.Profile{Name: "valid", DHCP: dhcp}, editing, nil, nil)
					layout, form, _ := editorTestParts(t, primitive)
					app := tview.NewApplication().SetRoot(primitive, true)
					if expanded {
						// Reach and activate the toggle entirely by keyboard.
						editorTestKey(app, tcell.KeyBacktab)
						editorTestKey(app, tcell.KeyEnter)
					}
					var expected []tview.Primitive
					for i := 0; i < form.GetFormItemCount(); i++ {
						if (dhcp && i == 3) || (editing && i == 6) {
							continue
						}
						expected = append(expected, form.GetFormItem(i))
					}
					for i := 0; i < form.GetButtonCount(); i++ {
						expected = append(expected, form.GetButton(i))
					}
					screen := editorTestScreen(t, 32, 12)
					layout.SetRect(0, 0, 32, 12)
					form.focusAt(0)
					check := func(index int) {
						t.Helper()
						layout.Draw(screen)
						if app.GetFocus() != expected[index] {
							t.Fatalf("focus %d = %T %p; want %T %p", index, app.GetFocus(), app.GetFocus(), expected[index], expected[index])
						}
						_, y, _, h := app.GetFocus().GetRect()
						_, top, _, height := form.GetInnerRect()
						if y < top || y+h > top+height {
							t.Fatalf("focused control %d outside viewport: y=%d height=%d top=%d viewport=%d", index, y, h, top, height)
						}
					}
					wheel := func(action tview.MouseAction) {
						t.Helper()
						x, y, _, _ := form.GetInnerRect()
						consumed, _ := layout.MouseHandler()(action, tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
						if !consumed {
							t.Fatal("wheel not consumed")
						}
					}
					for i := range expected {
						check(i)
						if i < len(expected)-1 {
							wheel(tview.MouseScrollDown)
						}
					}
					wheel(tview.MouseScrollDown)
					check(len(expected) - 1) // No wrapping at the bottom.
					for i := len(expected) - 2; i >= 0; i-- {
						wheel(tview.MouseScrollUp)
						check(i)
					}
					wheel(tview.MouseScrollUp)
					check(0) // No wrapping at the top.
					for i := 1; i <= len(expected); i++ {
						editorTestKey(app, tcell.KeyTab)
						check(i % len(expected))
					}
					for i := len(expected) - 1; i >= 0; i-- {
						editorTestKey(app, tcell.KeyBacktab)
						check(i)
					}
				})
			}
		}
	}
}

func TestProfileEditorMissingCallbacks(t *testing.T) {
	primitive := profileEditor(config.Profile{Name: "valid"}, false, nil, nil)
	_, _, errorText := editorTestParts(t, primitive)
	app := tview.NewApplication().SetRoot(primitive, true)
	editorTestKey(app, tcell.KeyCtrlS)
	if errorText.GetText(false) == "" {
		t.Fatal("missing save callback must be visible")
	}
	editorTestKey(app, tcell.KeyEscape) // A nil cancel callback is a safe no-op.
}
