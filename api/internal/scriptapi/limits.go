package scriptapi

import "time"

// Limits of one run and of one chain (spec §7.5).
const (
	// RunBudget is the weighted host-call budget of one run (S-33); each
	// operation costs its Op.Cost. The runner's frame count (500 calls) is
	// the backstop.
	RunBudget = 500
	// MaxWritesPerRun: writing calls in one run.
	MaxWritesPerRun = 100

	// A chain (S-15): every run set off by one click, event or tick.
	ChainMaxDepth  = 4   // depths 0 to 4; a run that would be depth 5 is refused
	ChainMaxRuns   = 20  // runs in one chain
	ChainMaxWrites = 200 // writes in one chain
	ChainTime      = 120 * time.Second

	// MaxCallsPerRun: drive.actions.call calls in one run (review 2,
	// Medium 4); the next fails quota and the run goes on. A called run
	// can't call, so a run and its calls are at most 1 + 5 runs, and the
	// chain's run count counts only the runs its events set off.
	MaxCallsPerRun = 5

	// The event call tree (external review 2026-11, lineage): every run
	// carries the ordered list of the runs that led to it.
	//   - ChainMaxPerHop: deliveries one chain may queue at one depth (a
	//     fan-out past it is skipped, chain_limit, limited "fanout");
	//     ChainMaxRuns bounds the chain's total.
	//   - A hook whose (binding, hook) is already in its own ancestry is a
	//     loop: skipped, loop_detected, unless it says reentrant = true;
	//     then it may come back max_repeats times (DefaultMaxRepeats, at
	//     most MaxRepeatsCap).
	//   - LineageMaxHops bounds the record (depth 0 to ChainMaxDepth, and a
	//     call's run one deeper, is never more than 6 hops).
	ChainMaxPerHop    = 8
	DefaultMaxRepeats = 1
	MaxRepeatsCap     = 3
	LineageMaxHops    = 8

	// MaxRevealed: items one run may show the person running it.
	MaxRevealed = 20
	// MaxOnly: values in one right's only-list.
	MaxOnly = 50
)

// HopTime and HopWrites: what one run at depth d of a chain may spend
// (review B, Medium): fixed by its depth, never by what the chain's other
// runs spent, so no run (a read-only hook burning its time, say) decides
// whether another runs or writes. Halved at each depth: time chain, chain/2,
// … (at most the run's own limit); writes 100, 50, 25, 12, 6 (at most
// MaxWritesPerRun). A chain's totals are bounded by its runs: at most
// ChainMaxRuns runs, the root one at depth 0.
func HopTime(chain time.Duration, depth int) time.Duration {
	return chain >> depth
}

func HopWrites(depth int) int {
	return max(1, min(MaxWritesPerRun, ChainMaxWrites>>(depth+1)))
}

// Chain limit names, as script_chains.limited and the chain_limit error
// say which.
const (
	LimitDepth  = "depth"
	LimitRuns   = "runs"
	LimitWrites = "writes"
	LimitTime   = "time"
	LimitFanout = "fanout" // more than ChainMaxPerHop deliveries at one depth
	LimitLoop   = "loop"   // a hook found itself in its own ancestry
)

// PlaceholderPrefix starts every placeholder id a preview hands out
// ("plan:3"): a planned item that does not exist.
const PlaceholderPrefix = "plan:"
