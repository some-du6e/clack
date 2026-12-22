package taut

import "testing"

// Slack renames components between gantry builds (Slick's renamedComponents.ts).
// A plugin patching either the old or new name must reach Clack's boundary.
func TestRenamedComponentAliases(t *testing.T) {
	cases := []struct {
		alias  string
		target string
	}{
		{"BroadcastPreamble", "BaseBroadcastPreamble"},
		{"ContextMenuTrigger", "ContextMenuTriggerWithKeyboardFocus"},
		{"BaseMessageFile", "MessageFile"},
		{"BaseMrkdwnChannelComponent", "BaseMrkdwnChannel"},
		{"MenuFromTemplateInner", "MenuFromTemplate"},
	}
	h := newHarness(t)
	for i, tc := range cases {
		h.js(`
			const R = globalThis.React
			api.patchComponent(` + `'` + tc.alias + `'` + `, (Original) => (props) =>
				R.createElement('div', { className: 'alias-hit-` + tc.alias + `' }, R.createElement(Original, props)))
			return 1`)
		nodes := h.render(uint64(6100+i), tc.target, map[string]any{"$key": "k"})
		if !hasClass(nodes, "alias-hit-"+tc.alias) {
			t.Errorf("patching %q did not wrap %q: %v", tc.alias, tc.target, nodes)
		}
		if findNative(nodes, tc.target) == nil {
			t.Errorf("patching %q dropped native %q: %v", tc.alias, tc.target, nodes)
		}
	}
}
