package gpu

import (
	"time"

	"gioui.org/gpu/internal/driver"
)

// ProbeCmdBuffer (a throwaway probe).
func ProbeCmdBuffer(f func(time.Duration)) { driver.ProbeCmdBuffer = f }
