//go:build quorum_mut

package modbus

import "os"

// Mutations of the write path under a redundant pair (test plan §3.3),
// switched on like package quorum's (build tag quorum_mut,
// QUORUM_MUT=<name>):
//
//   - old_term_kept: a look that finds the gate open under another term of
//     the lease is not a reopen, so a write queued (or requeued) under the
//     earlier term still goes out (#1040 review).
//   - hold_forget_nothing: ForgetOutputs forgets nothing, so a rewrite:
//     binding re-asserts an earlier leadership's value under the takeover
//     hold (#710 (b2)).
//   - hold_safe_never_lands: a safe value's write landing never marks it
//     delivered (#710 (b2)).
//
// The shared link's rules (#1531):
//
//   - hold_under_conn: a write gets the link's turn while a timed-out
//     request is outstanding and waits it out under the connection's lock,
//     so other sources' reads wait behind it.
//   - rmw_read_before_hold: a bit's read-modify-write reads before taking
//     the write turn, so a hold between the two merges into a stale read.
//   - blind_counted: a Blind timeout counts as the unit's no-answer.
//   - clean_resend_off: a read whose timeout was blind is resent like any
//     other, so it can stay blind for ever.
//   - clean_not_first: when the line clears, a write goes ahead of a read
//     waiting to be resent alone.
//   - reads_starve: a waiting read can be passed by any number of writes.
//   - fenced_plain: a fenced write's failure is not told apart, so the
//     bystanders do not name its deadline.
//   - probe_off: a source offline by no-answer on a shared link polls
//     every block every period.
//   - join_skips_failure: a source that joins after the link's dial
//     failed, before its own first attempt, waits for the next dial.
//   - fenced_resets_ladder: a reset by a fenced write's deadline starts the
//     ladder over when others answered.
//   - suspect_ignored: a source whose last connection ended with it not
//     answering writes before it reads on the next.
//   - held_clean_uncapped: with the line held, clean reads keep passing a
//     write that one already passed.
//   - overdue_good: an overdue block on a shared link stays Good.
var mutOn = os.Getenv("QUORUM_MUT")

func mut(name string) bool { return name == mutOn }
