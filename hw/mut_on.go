//go:build quorum_mut

package hw

import "os"

// Mutations of the command path under a redundant pair (test plan §3.3),
// switched on like package quorum's (build tag quorum_mut,
// QUORUM_MUT=<name>):
//
//   - gate_per_batch: the gate is read once per batch, as before #710 PR
//     3b-3a, not before each command, and commands get no deadline.
//   - old_term_sent: a command queued under an earlier term of the lease
//     is sent after this replica wins it again (#1040 review).
//   - wired_gate_forgotten: a Wired command forgets the value it dropped at
//     a closed gate, so the first value after the reopen is sent (#1458 15b).
//   - action_release_sent: a Wired action's FALSE release is sent.
//   - wired_gate_unrecorded: a Wired value equal to the one dropped at a
//     closed gate is not recorded as handed, so its next re-hand fires.
//   - wired_term_kept: a new lease term keeps the Wired commands' memory.
//   - wired_gate_per_key: the gate is read per command, not once per call.
//   - conflict_sent: two actions of one write rising in one call are both
//     sent.
var mutOn = os.Getenv("QUORUM_MUT")

func mut(name string) bool { return name == mutOn }
