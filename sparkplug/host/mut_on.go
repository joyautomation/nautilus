//go:build quorum_mut

package host

import "os"

// Mutations of the command path under a redundant pair (test plan §3.3),
// switched on like package quorum's (build tag quorum_mut,
// QUORUM_MUT=<name>):
//
//   - old_term_kept: a look that finds the lease under another term than
//     the last is not seen, so a command held or parked under the earlier
//     term is still published (#1040, 3b-3b).
//   - host_enter_after_gate: a command is counted for a switchover's drain
//     only after the gate is read, so a drain can miss one that read it
//     open just before it closed (#710 d1b).
//
// And of the edge's Quality property (#1458 slice 14):
//
//   - quality_property_ignored: the host reads no Quality property, only
//     is_null.
//   - members_rolled_up: a binding with MemberQuality rolls its members'
//     words into its own instead of reporting each under its path.
//
// And of a struct wiring both: command (Binding.Command, #1458 slice 14c),
// which goes out once, at its one flush, or never:
//
//   - command_parked: one for a dark node is parked for its birth.
//   - command_held: one the host cannot send now (no session, a closed
//     gate) stays pending for later.
//   - command_requeued: one whose publish failed is put back.
//   - command_owed: one the runtime moved while it was in flight is owed
//     again when it lands (markWritten's #940 rule).
//   - command_late_sent: one past CommandGiveUp is still published.
//   - command_drop_clears_newer: dropping a late one in a flush also drops
//     a newer one for the same leaf, handed meanwhile.
//   - command_write_unbounded: a host with command bindings sets no write
//     timeout on its publishes.
//   - link_loss_uncounted: a connection lost is neither counted nor logged.
//
// And of a written tag's quality (outputs.go):
//
//   - wish_reads_good: a written tag whose node reports another value is Good.
//   - undelivered_member_counts: a template member the node never sent counts
//     as reported, at this host's zero.
//   - delivered_survives_birth: a member a new birth leaves out still counts
//     as reported, at the earlier session's value.
//   - standby_vouches: a replica that has led compares its old values as a
//     standby too.
//   - array_not_compared: an array in a written struct always agrees.
//
// And of a written tag's companions (addReportedLocked):
//
//   - reported_good_while_away: __ReportedGood is TRUE for any value held,
//     whatever its quality.
//   - reported_unjudged: __Reported is always Good.
//
// And of a command's age (commandage.go), which goes out within
// CommandMaxAge of the hand-over or never:
//
//   - never_expires: a held command of any age is still sent.
//   - clock_from_park: the age starts when a command is parked for a dark
//     site, not when it was handed over, so a broker break before the park
//     does not count.
//   - requeue_restamps: a command put back after a failed publish starts
//     its age again.
//   - expiry_rearms: an expiry forgets the value handed over, so the same
//     value handed over again (every scan) is a new command.
//   - term_restamps: a leader that wins its lease back and is handed its
//     unsent value again takes it for a new command.
//   - expiry_only_at_birth: nothing expires until the site births (no timer).
//   - expiry_uncounted: an expiry is not counted (Status.WriteExpired).
//   - superseded_kept: a value the program replaces stays parked (or
//     pending) beside its replacement.
//   - orphan_sent: a held value of a plain tag with no age on record is
//     sent, as if it had no age to keep.
//   - term_forgets_baseline: a term move forgets values never commanded (the
//     baseline), so the push answering it sends them.
//   - wall_ignored: only the monotonic clock ages a command, so time the
//     machine spent suspended does not count.
//   - forget_keeps_age: an output an operator wrote again (ForgetOutput)
//     keeps the old command's age, so a re-press after an expiry expires
//     at once.
//   - forget_at_once: ForgetOutput forgets the old command's age at once,
//     not at the hand-over, so a value still held for the tag in between
//     is dropped as an orphan.
//   - rebirth_rearmed: an operator's write of TRUE to a __Rebirth that
//     holds TRUE requests another rebirth.
//   - term_loses_rebirth: a __Rebirth still unsent when the term moves is
//     dropped and kept as handed over, so no later push requests it.
//
// And of a member write's encoding (every member binding):
//
//   - member_widest_datatype: it goes out as Int64/Double, not the
//     member's own datatype.
//   - member_wraps: a value out of the datatype's range is sent, wrapped.
//   - enum_by_name_lost: an enumerated value handed by name goes out as 0.
var mutOn = os.Getenv("QUORUM_MUT")

func mut(name string) bool { return name == mutOn }
