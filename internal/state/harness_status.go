package state

import "time"

// HarnessState is the supervisor's lifecycle phase.
type HarnessState int

const (
	HarnessStopped HarnessState = iota
	HarnessStarting
	HarnessReady
	HarnessFailed
)

func (s HarnessState) String() string {
	switch s {
	case HarnessStarting:
		return "starting"
	case HarnessReady:
		return "ready"
	case HarnessFailed:
		return "failed"
	}
	return "stopped"
}

// HarnessEndpoint is an authenticated dsh web origin.
type HarnessEndpoint struct {
	// Origin is scheme://host:port, without a path.
	Origin string
	// Cookie is the `name=value` pair sent with every request.
	Cookie string
}

// PluginProgress is parsed harness plugin / overlay load progress for the boot UI.
type PluginProgress struct {
	// Ready is the number of completed steps (overlays mounted or runtime entries activated).
	Ready int
	// Total is the step count when known; zero means indeterminate.
	Total int
	// Phase is a short machine tag: "overlays", "runtime".
	Phase string
	// Detail names the current item when known.
	Detail string
}

// HarnessStatus is one observable snapshot of the supervisor.
type HarnessStatus struct {
	// Generation identifies the owned process attempt, including same-port restarts.
	Generation int
	State      HarnessState
	Endpoint   HarnessEndpoint
	// Err explains a Failed state.
	Err error
	// RuntimeFailure marks a Failed status whose process had already reached
	// Ready before it exited, the native snapshot's failure.phase="runtime";
	// the boot page titles it 桌面端意外退出 rather than 桌面端启动失败.
	RuntimeFailure bool
	// Source names the launcher of the current or last attempt.
	Source string
	// Attempt counts automatic restarts since the last stable Ready period.
	Attempt int
	// PluginLoad carries overlay/runtime plugin progress for the boot page.
	PluginLoad PluginProgress
	// Recovery is true when this attempt skips the user plugin layer.
	Recovery bool
	// RecoveryActive includes queued retries and their startup attempt.
	RecoveryActive bool
	// RecoveryScheduled distinguishes a queued retry from its running attempt.
	RecoveryScheduled bool
	// RecoveryCancelled suppresses automatic retries until the next manual start.
	RecoveryCancelled bool
	// FailureAt is when a Failed state was recorded; FailureCode and
	// FailureSignal carry the process exit detail when the failure had one.
	FailureAt     time.Time
	FailureCode   string
	FailureSignal string
	// ACPMounted reports whether the dsh-acp-agents overlay was mounted for this launch.
	ACPMounted bool
}
