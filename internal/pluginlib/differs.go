package pluginlib

// Plugins both systems ship that don't do the same thing: the Library
// doesn't pick one for these, Install asks, and each version says what it
// has (Karim, 2026-12-18: "if its not the exact same thing it should say,
// hey taut has no pfps and slick has pfps which one do u want"). Each line
// was read from both sources at the Library's commits; a pair not listed
// here does the same thing in both, and Install takes the better one.
var differs = map[Pair]Diff{
	{Taut: "BetterTypingIndicator", Slick: "BetterTypingIndicator"}: {
		Taut:  "Names only, no profile pictures",
		Slick: "Names with profile pictures",
	},
	{Taut: "QuickJoin", Slick: "QuickJoin"}: {
		Taut:  "Join channel in a channel's right-click menu",
		Slick: "Double-click a channel link to join; Join on code channel cards",
	},
	{Taut: "FasterSlack", Slick: "Snappy"}: {
		Taut:  "Pauses Slack's layout while resizing the window",
		Slick: "Disables animations, duplicate stylesheets, GPU blocklist, crash reporter and spellcheck",
	},
	{Taut: "HuddleActivity", Slick: "HuddleMuteDetector"}: {
		Taut:  "Full huddle log: joins, mutes, settings changes and toasts",
		Slick: "Shows who muted you in a huddle",
	},
	{Taut: "NativeAtChannel", Slick: "bChannel"}: {
		Taut:  "Sends @channel/@here through the at-channel app",
		Slick: "Sends @channel/@here through bChannel's /bchannel relay",
	},
}

// Diff is what each version of a plugin has that the other doesn't, as
// one short line each for Install's choice.
type Diff struct{ Taut, Slick string }

// For is sys's line.
func (d Diff) For(sys string) string {
	if sys == Slick {
		return d.Slick
	}
	return d.Taut
}

// DiffOf is how the Taut plugin tautID and the Slick plugin slickID
// differ; ok is false when they do the same thing.
func DiffOf(tautID, slickID string) (Diff, bool) {
	d, ok := differs[Pair{Taut: tautID, Slick: slickID}]
	return d, ok
}
