package tui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// Keep the entire interface neutral and light, including primitives created
// later for editors, logs, confirmations, and terminal-size warnings.
var (
	themeBackground = tcell.GetColor("#f7f7f5")
	themeSurface    = tcell.GetColor("#ebebe7")
	themeSelection  = tcell.GetColor("#d6d6ce")
	themeText       = tcell.GetColor("#242424")
	themeMuted      = tcell.GetColor("#60605a")
	themeBorder     = tcell.GetColor("#94948a")
	themeError      = tcell.GetColor("#a32424")
)

func init() {
	// tview copies Styles when constructing primitives. Set it once, before
	// any UI or worker is created, rather than mutating it during rendering.
	tview.Styles = tview.Theme{
		PrimitiveBackgroundColor:    themeBackground,
		ContrastBackgroundColor:     themeSurface,
		MoreContrastBackgroundColor: themeSelection,
		BorderColor:                 themeBorder,
		TitleColor:                  themeText,
		GraphicsColor:               themeBorder,
		PrimaryTextColor:            themeText,
		SecondaryTextColor:          themeMuted,
		TertiaryTextColor:           themeMuted,
		InverseTextColor:            themeBackground,
		ContrastSecondaryTextColor:  themeMuted,
	}
}

func lightSelectedStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(themeText).Background(themeSelection).Bold(true)
}

func lightList() *tview.List {
	return tview.NewList().SetSelectedStyle(lightSelectedStyle())
}

func lightButton(label string) *tview.Button {
	return tview.NewButton(label).SetActivatedStyle(lightSelectedStyle())
}

func lightForm() *tview.Form {
	return tview.NewForm().SetButtonActivatedStyle(lightSelectedStyle())
}

func lightModal() *tview.Modal {
	return tview.NewModal().
		SetButtonStyle(tcell.StyleDefault.Foreground(themeText).Background(themeBackground)).
		SetButtonActivatedStyle(lightSelectedStyle())
}
