package driver

import "time"

// ProbeCmdBuffer (a throwaway probe) hears how long each new command buffer took.
var ProbeCmdBuffer func(time.Duration)
