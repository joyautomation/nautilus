//go:build quorum_mut

package server

import "os"

// Mutations of the pair's operator-intent wiring (#710), switched on like
// package quorum's (build tag quorum_mut, QUORUM_MUT=<name>):
//
//   - ack_clear_off: an acknowledged alarm back to normal proposes no
//     ack-clear, so a takeover carries the ack to a new occurrence;
//   - alarm_view_ignored: a synced takeover restores the replica's own
//     retain instead of the log's alarm view;
//   - engine_not_reset: a takeover restores the view over the engine's
//     frozen operator state instead of resetting it first;
//   - reconcile_before_restore: the log counts as live from the lease on,
//     before the takeover restored the view, so Reconcile clears every
//     carried ack against the unrestored engine (#1033 CI);
//   - cluster_ops_proxied: the pair's operator commands go through the
//     standby proxy like a write, so a standby that knows no leader
//     refuses them with a 503 (#1029 3c-3a);
//   - redundancy_same_origin: without an auth: block, the pair's operator
//     commands take the write rule (same-origin with no credential);
//   - retained_stale_ignored: a takeover restores a superseded log's
//     retained substitutes (#1029 3c-3c-2a);
//   - adopt_ignores_log: a late committed ack adopts the standing
//     occurrence though the log shows its own ended (#715);
//   - adopt_under_mu: Reconcile asks the oplog node under AlarmLog.mu
//     (the inverse of the apply's lock order);
//   - engine_event_waits: the engine's hook takes AlarmLog.mu on the
//     scan instead of handing off (#1053);
//   - clear_any_later_ack: a late hand-off clears an ack of a later
//     occurrence;
//   - clear_ack_taken_after: a late hand-off clears an ack the view took
//     after its event fired;
//   - engine_event_blocks: the engine's hook blocks when the hand-off
//     is full;
//   - clear_while_engine_holds: a late hand-off clears an ack the engine holds;
//   - clear_without_livemu: a late hand-off is judged without waiting out an in-flight Apply;
//   - reconcile_without_livemu: Reconcile reads the engine's acks and the view's without liveMu;
//   - ack_clear_any_occurrence: an ack-clear naming one occurrence removes another occurrence's ack;
//   - engine_event_takes_livemu: the engine's hook waits on liveMu on the
//     scan;
//   - superseded_alarms_kept: a superseded log's acks and shelves are
//     carried by a takeover, and kept by a leader that learns it.
//   - link_replay_applied: a committed ack naming a spent ack link is applied again (#715);
//   - link_spent_unchecked: an ack link already used is not refused before it is proposed or applied (#715);
//   - link_ignores_standing: an ack link acts for a user who is not enabled or not in the users file (#715);
//   - revoke_keeps_sessions: a role taken away on the running controller leaves the person's browser sessions open (#1568);
//   - grant_beyond_giver: a live grant gives a role allowing what its giver does not hold (#1568);
//   - revoke_last_users: a live revoke takes the users permission from the last who holds it (#1568);
//   - grants_prev_unchecked: a live role change from the pair's log applies though it was planned on an older state (#1568);
//   - grants_peer_unchecked: a live role change is proposed though the other controller's build does not apply it (#1568);
//   - grants_logged_alarm: a live change both controllers hold through the log raises the live-grants alarm (#1568);
//   - live_fold_keeps_manifest: a live change back to the manifest's grants keeps an entry instead of dropping it (#1568);
//   - grants_alone_overwritten: a logged live change overwrites an entry the controller holds alone (#1568);
//   - grants_replay_over_newer: a start's replay or a catch-up folds an older live change over the file's newer one (#1568);
//   - grants_alone_spread: a live grant or revoke on a name held alone carries that list to the other controller (#1568);
//   - grants_emptied_kept_shared: a log emptied in process leaves the live entries marked shared (#1568);
//   - grants_vouch_not_restamped: a vouch that keeps the log leaves the live entries under the older history (#1568);
//   - grants_emptied_not_cleared: a log emptied in process (Rebind, OnEmptied) neither forgets its history nor marks the live entries alone (#1568);
//   - grants_tell_refused: a live change that applied nowhere resolves an "outcome unknown" as committed (#1568);
//   - grants_flush_unwaited: a stop closes the journal without waiting for any entry written apart from an apply (a live change, a resolution, a lapse) (#1568);
//   - resolution_flush_unwaited: a stop closes the journal without waiting for the resolution of an "outcome unknown" (#1568);
//   - lapse_flush_unwaited: a stop closes the journal without waiting for the entries of a lapse just applied (#1568);
//   - grants_save_unwaited: a stop does not wait for the live grants file (#1568);
//   - grants_emptied_mark_unwaited: a stop does not wait for the marks of a log emptied in process (#1568);
//   - link_sign_in_ignored: ack-from-notification: sign-in lets the link alone acknowledge (#715);
//   - link_needs_write_rule: an ack link without an auth: block needs NAUTILUS_TOKEN too (#715);
//   - link_not_forwarded: a standby answers an ack link itself instead of forwarding it to the leader (#715);
//   - link_reason_html: a refused ack link is journalled with its page's HTML as the reason (#715);
//   - link_acks_on_standby: a replica that does not lead acknowledges an ack link on its own engine (#715);
//   - link_session_cookie_refused: a signed-in browser from another origin is refused on a link in link mode instead of the link alone acting (#715);
//   - inbound_unsigned: a provider's reply or keypress is taken without its signature checking (#715);
//   - inbound_tries_unlimited: a person who sent too many wrong reply codes is not refused (#715);
//   - inbound_callee_unchecked: a keypress acknowledges though the call's number is not the person's (#715);
//   - inbound_any_key: a keypress other than 1 acknowledges (#715);
//   - inbound_status_on_wire: a refused reply or keypress answers the provider with its status instead of 200 TwiML (#715);
//   - inbound_not_forwarded: a standby answers a provider's reply itself instead of forwarding it to the leader (#715);
//   - voice_link_acks_here: a call's keypress URL acknowledges as an ack link (#715);
//   - inbound_replies_unlimited: a person is texted every refusal of their replies, without limit (#715);
//   - inbound_no_global_budget: the controller-wide budget of wrong reply codes is not enforced (#715);
//   - inbound_any_alarm: a reply code is tried against every standing occurrence, not only those whose escalation can page the person by SMS (#715);
//   - inbound_unknown_as_refused: an inbound ack the pair's log did not confirm is journalled as refused (#715);
//   - sms_ack_offered_while_suspended: an SMS page offers a reply code while SMS acknowledgements are suspended (#715);
//   - inbound_stale_code_counted: a good code for an occurrence acknowledged since counts as a wrong code (#715);
//   - leader_headers_unbounded: a standby's forward waits for the leader's response headers without a deadline (#710);
//   - beside_rev_unseen: a delta stream never says that an alarm shown beside the engine's moved;
//   - beside_ack_unfiltered: an ack naming an alarm that is only shown reaches the engine or the pair's log;
//   - preview_journalled: a dry run of an online edit or an activation is journalled as if it had happened (#1661 PR3);
var mutOn = os.Getenv("QUORUM_MUT")

func mutServer(name string) bool { return name == mutOn }
