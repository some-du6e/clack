package theme

// DefaultUIFont is the UI font SetDefaultUIFont last set (nil: Lato), for
// a caller that rebuilds the shaper with more families (slackc's
// @font-face loader).
func DefaultUIFont() *UIFont { return defaultUI.Load() }
