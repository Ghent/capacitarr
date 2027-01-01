package orchestrator

// RunAccumulator collects per-cycle metrics across multiple disk group
// evaluations within a single engine run. Each disk group gets its own
// GroupAccumulator. Not shared across goroutines — the poller runs
// single-threaded.
type RunAccumulator struct {
	Groups map[uint]*GroupAccumulator

	// dispatched holds the items that were handed on in this run, by db.ItemKey. A
	// collection on several disks comes up once for each of them.
	dispatched map[string]bool
	approvals  map[uint]*approvalPlan
}

// approvalPlan is what a run found out about the approval queue of a disk group.
type approvalPlan struct {
	needed         map[string]bool // Items the user should decide about, by db.ItemKey
	evaluated      bool            // False if the queue must be left alone
	belowThreshold bool
}

// NewRunAccumulator creates a RunAccumulator with an initialized map.
func NewRunAccumulator() *RunAccumulator {
	return &RunAccumulator{
		Groups:     make(map[uint]*GroupAccumulator),
		dispatched: make(map[string]bool),
		approvals:  make(map[uint]*approvalPlan),
	}
}

// approvalsOf returns the plan for a disk group, creating it if needed.
func (a *RunAccumulator) approvalsOf(groupID uint) *approvalPlan {
	if a.approvals[groupID] == nil {
		a.approvals[groupID] = &approvalPlan{needed: make(map[string]bool)}
	}
	return a.approvals[groupID]
}

// GetOrCreate returns the accumulator for a disk group, creating it if needed.
func (a *RunAccumulator) GetOrCreate(groupID uint, mountPath, mode string) *GroupAccumulator {
	if ga, ok := a.Groups[groupID]; ok {
		return ga
	}
	ga := &GroupAccumulator{MountPath: mountPath, Mode: mode}
	a.Groups[groupID] = ga
	return ga
}

// Totals returns aggregate counts across all groups for engine stats.
func (a *RunAccumulator) Totals() (evaluated, candidates, protected, collections int64, freedBytes int64) {
	for _, ga := range a.Groups {
		evaluated += ga.Evaluated
		candidates += ga.Candidates
		protected += ga.Protected
		collections += ga.Collections
		freedBytes += ga.FreedBytes
	}
	return
}

// GroupAccumulator collects per-group metrics for a single disk group evaluation.
type GroupAccumulator struct {
	MountPath     string
	Mode          string
	Evaluated     int64
	Candidates    int64
	Protected     int64
	FreedBytes    int64
	Collections   int64
	DiskUsagePct  float64
	DiskThreshold float64
	DiskTargetPct float64
	// Items sent for deletion, or Simulated if deletions are turned off. Both are 0 in
	// dry-run mode.
	Sent      int
	Simulated int
	// Sunset-mode counters (zero for other modes)
	SunsetQueued int
	SunsetSaved  int
	// Space that is still needed after the run, see Orchestrator.reportShortfall.
	MissingBytes int64
	// Items not dispatched because the in-memory deletion queue was full.
	QueueFullSkipped int
	// The disk is so full that it should be cleaned up. Only set if the run got that far.
	CleanupNeeded bool
	// Why the cleanup is paused, or why it failed. Empty if it did not.
	PauseReason string
	FailReason  string
}

// Values of GroupAccumulator.FailReason.
const (
	failedOnError          = "because of an error (check the logs)"
	failedWithoutThreshold = "because no sunset threshold is set"
)
