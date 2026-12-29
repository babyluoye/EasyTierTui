package tui

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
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
	if form.GetFormItemCount() != 11 || form.GetButtonCount() != 2 {
		t.Fatalf("field/button counts = %d/%d", form.GetFormItemCount(), form.GetButtonCount())
	}
	if form.GetButton(0).GetLabel() != "保存" || form.GetButton(1).GetLabel() != "取消" {
		t.Fatal("missing Chinese save/cancel buttons")
	}
	values := []string{
		"home-1", "中文 网络", " 密码🙂 ", " 10.1.2.3/24 ", "主机🙂", "实例-一", "tun-home", " 1400 ",
		"tcp://0.0.0.0:11010, udp://[::]:11010,", " tcp://example.org:11010 , , wss://example.org/path ",
		`--name "hello 世界" --empty "" --path 'C:\目录\file'`,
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
	if app.GetFocus() != form.GetFormItem(1) {
		t.Fatal("editing must skip the disabled name")
	}
	// Even programmatic text changes cannot rename a profile in editing mode.
	editorTestField(form, 0).InputHandler()(tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone), func(tview.Primitive) {})
	if editorTestField(form, 0).GetText() != original.Name {
		t.Fatal("disabled name accepted keyboard input")
	}
	editorTestField(form, 0).SetText("attempted-rename")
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
	editorTestField(form, 1).SetText("未丢失的草稿🙂")
	app.SetFocus(form.GetButton(0))
	editorTestKey(app, tcell.KeyEnter)
	if got := errorText.GetText(false); got != tview.Escape("保存失败："+failure) {
		t.Fatalf("inline error = %q", got)
	}
	if cancels != 0 || saves != 1 || app.GetFocus() != form.GetButton(0) || editorTestField(form, 1).GetText() != "未丢失的草稿🙂" {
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
		{"config name required", 0, ""}, {"unsafe name", 0, "../bad"},
		{"name length", 0, strings.Repeat("a", 65)}, {"IPv4", 3, "not-an-ip"},
		{"IPv6 is not IPv4", 3, "::1"}, {"MTU text", 7, "many"}, {"MTU zero", 7, "0"}, {"MTU too large", 7, "65536"},
		{"unclosed arguments", 10, `--x "oops`}, {"newline argument", 10, "'line\nbreak'"},
		{"secret controls", 2, "do-not-display\x00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			primitive := profileEditor(config.Profile{Name: "valid"}, false, func(config.Profile) error { calls++; return nil }, nil)
			_, form, errorText := editorTestParts(t, primitive)
			editorTestField(form, tt.index).SetText(tt.value)
			app := tview.NewApplication().SetRoot(primitive, true)
			editorTestKey(app, tcell.KeyCtrlS)
			if calls != 0 || errorText.GetText(false) == "" {
				t.Fatalf("invalid draft reached save or lacked inline error: calls=%d, error=%q", calls, errorText.GetText(false))
			}
			if strings.Contains(errorText.GetText(false), "do-not-display") {
				t.Fatal("error disclosed the password")
			}
		})
	}
	for _, profile := range []config.Profile{
		{Name: "ok"}, {Name: "ok", IPv4: "10.0.0.1", MTU: "1"},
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
			if editing {
				first = 1
			}
			editorTestKey(app, tcell.KeyTab)
			if app.GetFocus() != form.GetFormItem(first+1) {
				t.Fatal("Tab did not move to the next field")
			}
			editorTestKey(app, tcell.KeyBacktab)
			if app.GetFocus() != form.GetFormItem(first) {
				t.Fatal("Shift+Tab did not move to the previous field")
			}
			editorTestKey(app, tcell.KeyBacktab)
			if app.GetFocus() != form.GetButton(1) {
				t.Fatal("Shift+Tab did not wrap to cancel, skipping the disabled name")
			}
			editorTestKey(app, tcell.KeyTab)
			if app.GetFocus() != form.GetFormItem(first) {
				t.Fatal("Tab did not wrap to the first editable field")
			}
			// Exercise focused-child dispatch: captures only on the parent do
			// not reliably handle these shortcuts in a real tview application.
			for i := first; i < form.GetFormItemCount()+form.GetButtonCount(); i++ {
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
	app.SetFocus(form.GetFormItem(2))
	layout.Draw(screen)
	x, y, width, _ := editorTestField(form, 2).GetRect()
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
	app.SetFocus(form.GetFormItem(1))
	for i := 1; i < form.GetFormItemCount()+form.GetButtonCount(); i++ {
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
