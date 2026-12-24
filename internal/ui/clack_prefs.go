package ui

// Preferences > Clack: Clack's own settings (updates, Replay
// introduction), out of Slack's Advanced page. The tab heads Clack's own
// tabs below the divider after Slack's tabs[] (Advanced stays last
// there), drawn with the same nav item (Slack's c-tabs__tab, a 15px
// Slack svgIcon at 9,7); Plugins and Themes follow it (Karim
// 2026-11-13: "clack should go down there with the custom" tabs).

const clackTabID = "clack"

// clackNav is the Clack tab's nav entry (extraNav puts it first, under
// the divider), drawn with Clack's own mark in the nav's icon colour
// (icons/clack.go's clack-logo, Karim 2026-11-15), not Slack's info.
var clackNav = navExtra{id: clackTabID, label: AppName, icon: "clack-logo"}

// clackIntroRow is the tab's second row, Replay introduction: branch
// intro-motion's self-contained prefsReplayIntroRow, hooked in from that
// file (an init doing clackIntroRow = (*prefsModal).prefsReplayIntroRow),
// so either branch can merge first. nil: the slot stays empty.
var clackIntroRow func(p *prefsModal, f *prefsForm)

// clackPage is the Clack tab: three calm rows at most, no headings or notes
// (Karim, 2026-11-10: "keep the settings thing calm, 3 max"). Updates
// (one row: automatic download, the step, its button), Replay
// introduction. Live updates have no switch: they're always on, as in
// Slack (realtime.go). Troubleshooting (logs, Copy Diagnostics,
// freeze reports) is Help > Troubleshooting (appmenu.go). The one
// exception is the experimental Blood Engine card at the bottom
// (blood_engine_card.go), which is deliberately not calm.
func (p *prefsModal) clackPage(f *prefsForm) {
	p.updatesSection(f) // update_check.go
	if clackIntroRow != nil {
		clackIntroRow(p, f)
	}
	p.bloodEngineSection(f)
}
