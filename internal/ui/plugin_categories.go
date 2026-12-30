package ui

import "github.com/some-du6e/clack/internal/pluginlib"

// One category taxonomy for Taut's and Slick's plugins. Clack shows the two
// systems as one plugin list, so a category the two name differently
// (Taut's messageBox, Slick's composer) is one group, and the small ones
// are folded into their neighbours: Preferences > Plugins has six cards.

// pluginCategory is one group: its key, label and Slack icon.
type pluginCategory struct{ Key, Label, Icon string }

// pluginCategories are the groups in display order.
var pluginCategories = []pluginCategory{
	{"messages", "Messages", "message"},
	{"messageBox", "Composer", "compose"},
	{"people", "People & channels", "user"},
	{"sounds", "Huddles & sounds", "headphones"},
	{"app", "App & privacy", "settings"},
	{"fun", "Fun", "emoji"},
}

// limitedCategory is the card under them: the plugins that don't fully
// work in Clack, whatever they are for.
var limitedCategory = pluginCategory{"limited", "Limited compatibility", "warning"}

// pluginCategoryKeys maps each system's own category keys (Taut's
// PLUGIN_CATEGORIES in shared/Plugin.ts, Slick's in src/shared/settings.ts,
// and the keys the plugin library's index uses) to the groups.
var pluginCategoryKeys = map[string]map[string]string{
	pluginlib.Taut: {
		"messages": "messages", "messageBox": "messageBox", "people": "people", "privacy": "app",
		"app": "app", "fun": "fun", "other": "people",
	},
	pluginlib.Slick: {
		"messages": "messages", "composer": "messageBox", "people": "people", "channels": "people",
		"sounds": "sounds", "privacy": "app", "appearance": "app", "app": "app",
		"hackclub": "app", "other": "people",
	},
}

// funPlugins are for fun whatever their own category says.
var funPlugins = map[string]bool{
	"Australian": true, "Oneko": true, "oneko": true, "Censorship": true, "HaikuWarning": true, "bChannel": true,
	"OwlMode": true, "BringBackSlackbot": true, "CustomSlackbot": true, "ShutUpSlackbot": true,
}

// sharedCategory is the group of system's plugin id, whose own category is
// key (App & privacy when it has none Clack knows).
func sharedCategory(system, id, key string) pluginCategory {
	k := pluginCategoryKeys[system][key]
	if funPlugins[id] {
		k = "fun"
	}
	for _, c := range pluginCategories {
		if c.Key == k {
			return c
		}
	}
	return pluginCategories[categoryRank("app")]
}

// categoryRank is a group's place in the list.
func categoryRank(key string) int {
	for i, c := range pluginCategories {
		if c.Key == key {
			return i
		}
	}
	return len(pluginCategories)
}
