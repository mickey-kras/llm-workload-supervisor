package runtime

import (
	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

type WorkloadObservation struct {
	// Active reports a running unit that can use the GPU. It is false for
	// a unit whose model sleeps.
	Active    bool
	Exclusive bool
	// Sleeping reports a running unit whose vLLM holds its weights in host
	// memory and released the GPU.
	Sleeping bool
}

// Running reports whether the unit still owns a live workload process.
func (o WorkloadObservation) Running() bool { return o.Active || o.Sleeping }

type Snapshot struct {
	Workloads map[control.Workload]WorkloadObservation
}

func (s Snapshot) AnyActive() bool {
	for _, o := range s.Workloads {
		if o.Active {
			return true
		}
	}
	return false
}
