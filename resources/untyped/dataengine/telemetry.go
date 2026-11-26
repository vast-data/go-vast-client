package dataengine

import "github.com/vast-data/go-vast-client/core"

// Telemetry is the catch-all for telemetries-query routes that are not dedicated
// list collections (trace-tree, span-logs, count-functions, report execute).
type Telemetry struct {
	*core.VastResource
}
