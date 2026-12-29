package gpu

import "sync/atomic"

// ProbeReadOps (a throwaway probe) has every frame read its ops, as before patch 77.
var ProbeReadOps atomic.Bool
