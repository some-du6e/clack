package core

// Calls Slack never answers. The realtime socket alone is slow to notice a
// path that went away: a half-open connection stands until the pong timeout
// (90 s), and once it has dropped, Slack's troubleConnecting takes three
// failed connects over 30 s. Meanwhile a conversation can already say it
// couldn't load. So an unanswered call pings the socket at once
// (slack.RTM.Probe), and counts as connection trouble while no socket has
// said hello. Slack's client has the socket half only; its desktop app also
// gets sleep, wake and offline events from Chromium (online.go).

// watchReach follows the client's Unanswered.
func (a *App) watchReach() {
	// a live socket: the trouble of the calls before the ping was their own
	a.RTM.OnProbe = func() func() {
		mark := a.C.UnansweredMark()
		return func() { a.C.ClearUnansweredSince(mark) }
	}
	a.C.OnReach(func(unanswered, changed bool) {
		if unanswered {
			a.RTM.Probe()
		}
		if changed {
			go func() { // the call's caller may hold a lock emit needs
				a.emit(Event{Type: "client_online", Connected: a.ClientOnline()}) // redraw the banner
			}()
		}
	})
}
