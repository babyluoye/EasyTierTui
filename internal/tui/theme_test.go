package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode"

	"github.com/easytier/easytier-tui/internal/config"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

type themeTestCell struct {
	x, y  int
	ch    rune
	width int
	style tcell.Style
}

type themeTestFrame struct {
	rows [][]themeTestCell
}

// Copy cells while drawing is stopped (or on the simulation's event loop).
// Never retain SimulationScreen.GetContents' mutable backing slice.
func themeTestSnapshot(screen tcell.Screen) themeTestFrame {
	w, h := screen.Size()
	frame := themeTestFrame{rows: make([][]themeTestCell, h)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			ch, _, style, width := screen.GetContent(x, y)
			frame.rows[y] = append(frame.rows[y], themeTestCell{x, y, ch, width, style})
		}
	}
	return frame
}

func themeTestSimulationFrame(t *testing.T, r *runningSimulation) themeTestFrame {
	t.Helper()
	var frame themeTestFrame
	r.update(t, func() { frame = themeTestSnapshot(r.screen) })
	return frame
}

func (f themeTestFrame) region(x, y, w, h int) themeTestFrame {
	var out themeTestFrame
	for _, row := range f.rows {
		var cells []themeTestCell
		for _, cell := range row {
			if cell.x >= x && cell.x < x+w && cell.y >= y && cell.y < y+h {
				cells = append(cells, cell)
			}
		}
		if len(cells) > 0 {
			out.rows = append(out.rows, cells)
		}
	}
	return out
}

func themeTestBrightness(color tcell.Color) float64 {
	r, g, b := color.RGB()
	return .2126*float64(r) + .7152*float64(g) + .0722*float64(b)
}

// Check the rendered result, not a whitelist of named colors: a new blue,
// dark, inverse-video, or terminal-default background must not slip through.
func themeTestAssertLight(t *testing.T, frame themeTestFrame) {
	t.Helper()
	bad := 0
	for _, row := range frame.rows {
		for _, cell := range row {
			fg, bg, attrs := cell.style.Decompose()
			if attrs&tcell.AttrReverse != 0 {
				fg, bg = bg, fg
			}
			r, g, b := bg.RGB()
			lo, hi := min(r, g, b), max(r, g, b)
			if lo <= 190 || hi-lo >= 16 {
				if bad < 8 {
					t.Errorf("cell (%d,%d) %q has non-light/non-neutral background %v (RGB %d,%d,%d)", cell.x, cell.y, cell.ch, bg, r, g, b)
				}
				bad++
			}
			if cell.width > 0 && cell.ch != 0 && !unicode.IsSpace(cell.ch) &&
				(fg == tcell.ColorDefault || themeTestBrightness(fg) > 160 || themeTestBrightness(bg)-themeTestBrightness(fg) < 45) {
				if bad < 8 {
					t.Errorf("cell (%d,%d) %q lacks dark visible foreground: fg=%v bg=%v", cell.x, cell.y, cell.ch, fg, bg)
				}
				bad++
			}
		}
	}
	if bad > 0 {
		t.Fatalf("%d rendered cell color violations", bad)
	}
}

// Locate actual glyphs, skipping the continuation cells of Chinese labels.
func themeTestTextCell(t *testing.T, frame themeTestFrame, text string) themeTestCell {
	t.Helper()
	for _, row := range frame.rows {
		var runes []rune
		var cells []themeTestCell
		for i := 0; i < len(row); {
			cell := row[i]
			runes = append(runes, cell.ch)
			cells = append(cells, cell)
			i += max(1, cell.width)
		}
		if index := strings.Index(string(runes), text); index >= 0 {
			return cells[len([]rune(string(runes)[:index]))]
		}
	}
	t.Fatalf("rendered text %q not found", text)
	return themeTestCell{}
}

func themeTestBackground(cell themeTestCell) tcell.Color {
	fg, bg, attrs := cell.style.Decompose()
	if attrs&tcell.AttrReverse != 0 {
		return fg
	}
	return bg
}

func themeTestAssertTextColor(t *testing.T, frame themeTestFrame, text string, want tcell.Color) {
	t.Helper()
	cell := themeTestTextCell(t, frame, text)
	fg, bg, attrs := cell.style.Decompose()
	if attrs&tcell.AttrReverse != 0 {
		fg = bg
	}
	if fg.Hex() != want.Hex() {
		t.Errorf("rendered %q foreground = %v; want %v", text, fg, want)
	}
}

func TestThemeEditorRenderedStates(t *testing.T) {
	for _, editing := range []bool{false, true} {
		t.Run(fmt.Sprintf("editing=%v", editing), func(t *testing.T) {
			primitive := profileEditor(config.Profile{
				Name: "profile-name", NetworkName: "network-name", NetworkSecret: "secret",
				IPv4: "10.20.0.1", Hostname: "host-name", InstanceName: "instance-name",
				DevName: "tun-name", MTU: "1400", Listeners: []string{"tcp://0.0.0.0:11010"},
				Peers: []string{"tcp://peer:11010"}, ExtraArgs: []string{"--no-tun"},
			}, editing, func(config.Profile) error { return errors.New("SAVE_FAILURE") }, nil)
			layout, form, _ := editorTestParts(t, primitive)
			application := tview.NewApplication().SetRoot(primitive, true)
			screen := editorTestScreen(t, 120, 34)
			layout.SetRect(0, 0, 120, 34)
			draw := func() themeTestFrame {
				screen.Clear()
				layout.Draw(screen)
				frame := themeTestSnapshot(screen)
				themeTestAssertLight(t, frame)
				return frame
			}
			// Check both layouts, every input, checkbox state/focus, read-only
			// name, metadata, hints, labels, borders, and all three buttons.
			for _, expanded := range []bool{false, true, false, true} {
				if form.expanded != expanded {
					application.SetFocus(form.GetButton(2))
					editorTestKey(application, tcell.KeyEnter)
				}
				for i := 0; i < form.GetFormItemCount(); i++ {
					if editing && i == 6 {
						continue // The name is still rendered, but read-only.
					}
					application.SetFocus(form.GetFormItem(i))
					frame := draw()
					themeTestTextCell(t, frame, form.GetFormItem(i).GetLabel())
					themeTestTextCell(t, frame, "profile-name")
				}
				checkbox := form.GetFormItem(2).(*profileEditorCheckbox)
				for _, checked := range []bool{true, false} {
					checkbox.SetChecked(checked)
					application.SetFocus(checkbox)
					frame := draw() // Includes the disabled IPv4 when checked.
					x, y, w, h := checkbox.GetRect()
					if checked {
						cell := themeTestTextCell(t, frame.region(x, y, w, h), "X")
						if themeTestBackground(cell) != themeSelection {
							t.Error("focused checkbox did not retain the light selected style")
						}
					}
					application.SetFocus(form.GetButton(2))
					draw() // Unfocused checked/unchecked styles, too.
				}
			}
			var normal, selected tcell.Color
			for i := 0; i < form.GetButtonCount(); i++ {
				application.SetFocus(form.GetButton(i))
				frame := draw()
				x, y, w, h := form.GetButton(0).GetRect()
				// The editing notice also contains “保存”; sample the actual
				// button rectangle, not the earlier informational text.
				button := frame.region(x, y, w, h)
				if i == 0 {
					selected = themeTestBackground(themeTestTextCell(t, button, "保存"))
				} else {
					normal = themeTestBackground(themeTestTextCell(t, button, "保存"))
				}
			}
			if selected == normal {
				t.Error("focused form button is indistinguishable from its unfocused state")
			}
			editorTestKey(application, tcell.KeyCtrlS)
			frame := draw()
			themeTestAssertTextColor(t, frame, "SAVE_FAILURE", themeError)
		})
	}
}

func TestThemeMainRenderedFocusAndFooter(t *testing.T) {
	r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
	frame := themeTestSimulationFrame(t, r)
	themeTestAssertLight(t, frame)
	selected := themeTestBackground(themeTestTextCell(t, frame, "alpha"))
	normal := themeTestBackground(themeTestTextCell(t, frame, "bravo"))
	if selected == normal {
		t.Error("selected profile row is indistinguishable from an unselected row")
	}
	var toolbarRect [4]int
	var focusCount int
	r.update(t, func() {
		toolbarRect[0], toolbarRect[1], toolbarRect[2], toolbarRect[3] = r.u.toolbar.GetItem(0).GetRect()
		focusCount = len(r.u.focus)
	})
	idleButton := themeTestBackground(themeTestTextCell(t, frame.region(toolbarRect[0], toolbarRect[1], toolbarRect[2], toolbarRect[3]), "新建"))
	// Details, actions, and every toolbar button must keep the same light
	// treatment when focused; no button is activated by these changes.
	for i := 1; i < focusCount; i++ {
		r.update(t, func() { r.u.app.SetFocus(r.u.focus[i]) })
		frame = themeTestSimulationFrame(t, r)
		themeTestAssertLight(t, frame)
		if i == 3 {
			if themeTestBackground(themeTestTextCell(t, frame, "新建")) == idleButton {
				t.Error("focused toolbar button is indistinguishable from its unfocused state")
			}
		}
	}
	for _, failed := range []bool{false, true} {
		r.update(t, func() { r.u.message("THEME_FOOTER", failed) })
		frame = themeTestSimulationFrame(t, r)
		themeTestAssertLight(t, frame)
		want := themeText
		if failed {
			want = themeError
		}
		themeTestAssertTextColor(t, frame, "THEME_FOOTER", want)
		themeTestAssertTextColor(t, frame, "Tab/Shift+Tab", themeMuted)
	}
	if actions, _ := r.manager.calls(); len(actions) != 0 {
		t.Fatalf("color/focus checks dispatched service actions: %v", actions)
	}
}

func TestThemeOverlaysRendered(t *testing.T) {
	r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
	// These components are created after the main UI has already rendered.
	// Reopen them to catch code that temporarily changes and restores Styles.
	for repeat := 0; repeat < 2; repeat++ {
		r.update(t, func() { r.u.action("stop") })
		var rect [4]int
		for button := 0; button < 2; button++ {
			r.update(t, func() {
				_, layer := r.u.pages.GetFrontPage()
				modal := layer.(*modalLayer).Primitive.(*tview.Modal)
				modal.SetFocus(button)
				r.u.app.SetFocus(modal)
			})
			frame := themeTestSimulationFrame(t, r)
			themeTestAssertLight(t, frame)
			r.update(t, func() {
				_, modal := r.u.pages.GetFrontPage()
				rect[0], rect[1], rect[2], rect[3] = modal.GetRect()
			})
			dialog := frame.region(rect[0], rect[1], rect[2], rect[3])
			cancel := themeTestBackground(themeTestTextCell(t, dialog, "取消"))
			confirm := themeTestBackground(themeTestTextCell(t, dialog, "确认"))
			if cancel == confirm {
				t.Error("modal focused button is indistinguishable from its unfocused neighbor")
			}
		}
		r.update(t, r.u.closeOverlay)
		for _, overlay := range []string{"help", "logs"} {
			r.update(t, func() {
				if overlay == "help" {
					r.u.help()
				} else {
					r.u.action("logs")
				}
			})
			r.wait(t, overlay+" ready", func(f simulationFrame) bool {
				if overlay == "logs" {
					return f.overlay == "" && f.page == "main" && f.detailContent != r.u.details && !f.busy
				}
				return f.overlay == overlay && !f.busy
			})
			frame := themeTestSimulationFrame(t, r)
			themeTestAssertLight(t, frame)
			if overlay == "help" {
				themeTestTextCell(t, frame, "Ctrl+R")
			} else {
				themeTestTextCell(t, frame, "暂无日志")
			}
			// Focus overlay buttons directly: this is a color test, not a
			// test of child-to-parent keyboard dispatch.
			var buttons []tview.Primitive
			r.update(t, func() {
				var layout *tview.Flex
				if overlay == "logs" {
					layout = r.u.detailContent.(*tview.Flex)
				} else {
					_, page := r.u.pages.GetFrontPage()
					layout = page.(*modalLayer).Primitive.(*tview.Flex)
				}
				last := layout.GetItem(layout.GetItemCount() - 1)
				if form, ok := last.(*tview.Form); ok {
					for i := 0; i < form.GetButtonCount(); i++ {
						buttons = append(buttons, form.GetButton(i))
					}
				} else {
					buttons = append(buttons, last)
				}
			})
			for _, button := range buttons {
				r.update(t, func() { r.u.app.SetFocus(button) })
				themeTestAssertLight(t, themeTestSimulationFrame(t, r))
			}
			r.update(t, r.u.closeOverlay)
		}
	}
	if actions, _ := r.manager.calls(); fmt.Sprint(actions) != "[logs:easytier-tui-alpha logs:easytier-tui-alpha]" {
		t.Fatalf("overlays dispatched unexpected fake service calls: %v", actions)
	}
}

func TestThemeSmallTerminalWarningRendered(t *testing.T) {
	r := startSimulation(t, 140, 40, &simulationManager{}, simulationProfiles()...)
	for _, size := range [][2]int{{40, 12}, {69, 24}, {70, 23}, {1, 1}} {
		r.update(t, func() { r.screen.SetSize(size[0], size[1]) })
		frame := themeTestSimulationFrame(t, r)
		themeTestAssertLight(t, frame)
		if size[0] == 40 {
			themeTestTextCell(t, frame, "窗口太小")
		}
	}
}

func TestThemeLateCreatedComponentsRendered(t *testing.T) {
	// Creating and closing an editor must not restore tview's default blue
	// palette for later inputs, lists, forms, buttons, text views, or modals.
	_ = profileEditor(config.Profile{Name: "earlier"}, true, nil, nil)
	screen := editorTestScreen(t, 100, 30)
	for repeat := 0; repeat < 2; repeat++ {
		list := lightList().ShowSecondaryText(false).SetHighlightFullLine(true)
		list.AddItem("selected-row", "", 0, nil).AddItem("normal-row", "", 0, nil)
		form := lightForm().AddInputField("Late input", "visible-input", 0, nil, nil).
			AddButton("form-save", nil).AddButton("form-cancel", nil)
		button := lightButton("late-button")
		text := tview.NewTextView().SetText("late-text")
		root := tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(list, 4, 0, true).AddItem(form, 8, 0, false).
			AddItem(button, 1, 0, false).AddItem(text, 0, 1, false)
		root.SetRect(0, 0, 100, 30)
		application := tview.NewApplication().SetRoot(root, true)
		for _, focus := range []tview.Primitive{list, form.GetFormItem(0), form.GetButton(0), form.GetButton(1), button} {
			application.SetFocus(focus)
			screen.Clear()
			root.Draw(screen)
			frame := themeTestSnapshot(screen)
			themeTestAssertLight(t, frame)
			themeTestTextCell(t, frame, "visible-input")
			themeTestTextCell(t, frame, "late-text")
			if focus == list && themeTestBackground(themeTestTextCell(t, frame, "selected-row")) == themeTestBackground(themeTestTextCell(t, frame, "normal-row")) {
				t.Error("late-created list lacks a distinct selected row")
			}
		}
		modal := lightModal().SetText("Late modal").AddButtons([]string{"late-cancel", "late-confirm"})
		for i := 0; i < 2; i++ {
			modal.SetFocus(i)
			application.SetFocus(modal)
			screen.Clear()
			root.Draw(screen)
			modal.Draw(screen)
			frame := themeTestSnapshot(screen)
			themeTestAssertLight(t, frame)
			if themeTestBackground(themeTestTextCell(t, frame, "late-cancel")) == themeTestBackground(themeTestTextCell(t, frame, "late-confirm")) {
				t.Error("late-created modal lacks a distinct focused button")
			}
		}
	}
}
