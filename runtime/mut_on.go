//go:build quorum_mut

package runtime

import "os"

// Mutations of the runtime's side of a redundant pair, switched on like
// package quorum's (build tag quorum_mut, QUORUM_MUT=<name>):
//
//   - stale_retained_alarms_kept: a start after a superseded log keeps the
//     retain store's alarm acks and shelves (the old history's), so a
//     later unsynced takeover carries its shelves (#1177 review).
//   - takeover_keeps_first_scan: a takeover resets the frames but not the
//     first-scan flag, so FIRST_SCAN() stays FALSE on a takeover by a box
//     that led before (#710).
//   - image_copy_in_scan_encodes: the copy a scan makes of its frame for
//     the state stream also hashes the layout, work guard (a) keeps out of
//     the scan (#710 S1).
//   - image_seq_from_scans: an image is numbered by its program's scan
//     count, which an online edit resets, so the standby refuses the
//     images after an edit as older (#710 S1).
//   - image_crc_unchecked: a state image's checksum is neither written nor
//     checked (#710 S1).
//   - shadow_older_image_applied: the standby's shadow applies an image of
//     an older (term, seq) (#710 S1).
//   - shadow_layout_unchecked: the shadow applies a frame to a program of
//     another layout (#710 S1).
//   - shadow_stale_frame_kept: a task an image did not apply keeps
//     offering the older image's frame as current (#710 S1).
//   - image_size_unbounded: images over the size limits are encoded and
//     decoded (#710 S1).
//   - shadow_kept_after_leading: Shadow.Reset keeps the frames and the
//     position (#710 S1).
//   - stream_takeover_no_flush: a takeover reads the retain store without
//     flushing the newest state image first (#710 S1b).
//   - stream_leader_carries: a controller that leads still carries an image
//     into its retain store (#710 S1b).
//   - stream_old_image_carried: a standby carries an image older than the
//     position its retain store records (#710 S1b).
//   - stream_leader_saves_unmarked: a pair leader's saves do not record its
//     term in the retain store (#710 S1b).
//   - stream_stale_capture_sent: a frame copy made before a takeover
//     survives its reset, for the new leadership's stream (#710 S1b).
//   - stream_flush_after_io_read: a takeover's store read for live I/O comes before the flush, and the takeover loads that pre-flush read (#710 S1b review).
//   - stream_flush_unbounded: a takeover waits for a flush that never ends (#710 S1b review).
//   - stream_flush_term_unkeyed: a flush that ran for an earlier term counts for the new one (#710 S1b review).
//   - stream_failed_load_streams: a takeover whose retain store could not be read is not flagged, so its leader streams initial values (#710 S1b review).
//   - stream_store_bad_forgotten: a store read that failed before the takeover (the file moved aside) is not counted as its failed load (#710 S1b review).
//   - image_tags_carry_io: an image carries the inputs and outputs, which the field gives back and the first scan recomputes (#710 S2a).
//   - image_tags_written_only: an image carries only the tags a program writes, not an operator's (#710 S2a).
//   - image_tag_forced_value: an image carries a forced tag's forced value, not its actual one (#710 S2a).
//   - image_tags_at_take: a task's tags are copied when the image is taken, not at the end of the scan its frame was copied at (#710 S2a).
//   - image_source_unhashed: a task's image names no running source (#710 S2a).
//   - shadow_tags_layout_unchecked: the shadow applies the tags of a leader that carries another set (#710 S2a).
//   - image_tags_retained_twice: an image's store section carries the retained tags the retain section already carries (#710 S2a).
//   - copy_first_scan_only: an image is taken from the first copies, with no second round for the faster tasks, so a fast task's state can be as old as the slowest task's period (#710 S2c).
//   - copy_from_older_round: an image takes a copy made for an earlier round, whose image was never taken (#710 S2c).
//   - idle_copy_waits_for_the_scan: a copy between scans waits for a scan in progress (#2093).
//   - idle_copy_mid_scan: a copy between scans is made of a program in the middle of one (#2093).
//   - idle_copy_before_first_scan: a task that has not scanned since its state started over is copied, initial values and all (#2093).
//   - idle_copy_not_leading: a task is copied between scans while this runtime does not lead in the stream's term (#2093).
//   - idle_copy_of_fast_tasks: a task that scans within the stream's interval is copied between scans too (#2093).
//   - image_waits_for_the_scan: an image waits for the end of a scan in progress, however long (pair-image-midscan).
//   - mid_scan_tags_not_refreshed: an image taken during a scan has the tags that program writes as of the scan before, without an outside write since (pair-image-midscan).
//   - kept_frame_with_later_tags: an image taken as a scan commits has the frame of the scan before with that scan's tags, or an older kept frame with the store's (pair-image-midscan).
//   - mid_scan_image_goes_back: an image taken during a scan has a kept frame with the tags copied with it, though an earlier image had it with the store's (pair-image-midscan).
//   - mid_scan_end_not_kept: the end of a short scan an image was taken in the middle of is not copied (pair-image-midscan).
//   - mid_scan_stamp_by_phase: a task taken in the middle of its scan is asked for a second-phase copy nobody requested, once that scan ends (pair-image-midscan).
//   - kept_copy_survives_reset: an image taken during the first scan of a reset or edited program has its old frame (pair-image-midscan).
//   - long_scan_end_not_kept: the end of a long scan is copied only when an image was asked for (pair-image-midscan).
//   - sfc_command_not_kept: an image taken during a scan lacks the SFC command given just before it (pair-image-midscan).
//   - hot_first_scan_not_kept: an image waits for the end of a hot takeover's first scan (pair-image-midscan).
//   - image_retain_waits_for_the_scan: the stream reads the retain section live, under each program's lock (pair-image-midscan).
//   - image_retained_read_tag_by_tag: the retained tags of an image are read after it was taken, each under its own lock (pair-image-midscan).
//   - hot_resent_frame_fresh: hot-max-age does not count that an image's oldest frame is older than the image (pair-image-midscan).
//   - hot_no_age_check: a takeover goes hot on an image older than hot-max-age, or with hot-max-age 0 (#710 S2b).
//   - shadow_source_unchecked: the standby calls itself in sync with a leader that runs another source (redundancy-insync-differs).
//   - hot_source_unchecked: a takeover goes hot with a task running another source than the image's (#710 S2b).
//   - hot_partial_tasks: a takeover installs the tasks that fit and resets the rest, not all or none (#710 S2b).
//   - hot_globals_not_carried: a hot takeover installs the frames but not the image's tags (#710 S2b).
//   - hot_timer_not_rebased: a hot takeover keeps the timers on the old leader's clock (#710 S2b).
//   - hot_age_not_elapsed: a hot takeover rebases the timers to the image's arrival, not counting its age and the inputs wait (#710 S2b).
//   - hot_late_flush_installs: a takeover waits out a late flush and installs what it hands over (#710 S2b).
//   - hot_failed_flush_installs: a takeover whose flush failed (not on an unreadable own store) still goes hot (#710 S2b).
//   - hot_ticket_carried: a hot takeover keeps a READ/WRITE ticket of the old controller (#710 S2b).
//   - hot_retain_before_checks: a takeover over an unreadable own store loads the image's retained values before its checks, and keeps them when one fails (#710 S2b).
//   - image_tags_fb_not_carried: an image carries no global block instance, so a takeover goes on from the standby's own (#1661).
//   - image_instance_call_not_carried: a program's image section leaves out the global instances it calls (they go with the store's tags, not with the frame that steps them) (#1661).
//   - hot_global_instance_not_rebased: a hot takeover does not rebase a carried global instance's clock slots (#1661).
//   - hot_global_instance_ticket_carried: a hot takeover keeps a carried global READ/WRITE instance's ticket of the old controller (#1661).
//   - cold_global_instance_kept: a cold takeover keeps the global block instances (a timer from this controller's earlier leadership) instead of resetting them with the frames (#1661).
//   - retain_global_instance_not_saved: a retained global block instance is not saved (#1661).
//   - image_retained_instance_dropped: an image leaves out a retained global instance no program writes, as it does a retained tag the retain section holds (#1661).
//   - hot_missing_instance_kept: a hot takeover whose image lacks a global instance keeps the new leader's own instead of resetting and restoring it (#1661).
//   - image_instance_any_writer: a program that writes only an input of a global instance carries it in its image section, so a later copy can win over the caller's (#1661).
//   - commit_over_replaced_instance: a caller's commit publishes its step over a global instance replaced whole under its scan (a takeover's reset or install) (#1661).
//   - preload_instance_seed_shown: LoadRetained leaves the retained global instances at their seeds until the first scan (#1661).
//   - instance_reader_gets_live: a store reader and a scan view get the store's live global instance, not a copy (#1661).
//   - instance_change_by_pointer: a caller tells another writer's change of its global instance by pointer, which the live instance never changes, not by the tag's generation (#1661).
//   - group_instance_not_migrated: a group swap that changes the layout of a global instance's block leaves the stored instance as it was (#1661 PR3).
//   - group_instance_type_kept: a group swap that changes a global instance's block keeps the store's type of the tag as the old block (#1661 PR3).
//   - group_instance_seed_kept: a group swap that changes a global instance's block keeps its old seed, so a cold takeover or a retain restore puts the old layout back (#1661 PR3).
//   - group_second_caller_allowed: a group swap lets a second program call a global instance (#1661 PR3).
//   - group_pair_layout_allowed: on a redundant pair, a group swap changes the layout of a global instance's block (#1661 PR3).
//   - group_install_unlocked: a group swap installs each program under its own lock alone, after the instances changed, so scans run between (#1661 PR3).
//   - replay_one_by_one: a restart or takeover replays the kept online edits one at a time, each checked against the others as they run (#1661 PR3).
//   - hot_replay_unchecked: a hot takeover's precheck does not check the image's online edits together (#1661 PR3);
//   - retain_records_half_group: a retain save or an image may record half of a group of online edits (#1661 PR3);
//   - group_expr_binding_unchecked: a group ignores the expr: members that read a global instance by their program's block (#1661 PR3).
//   - write_before_takeover: a pair's new leader takes client writes and forces before its takeover, whose retained load undoes them (#1788, write.go).
//   - write_gate_ignores_term: the write gate takes a takeover of the last term for this one (a lease lost and regained between two scans) (#1788).
//   - write_gate_ignores_lease: the write gate does not ask the coordinator, so a lease lost with no scan since leaves it open (#1788, Fable N1).
//   - write_gate_per_op: the write gate is asked per item of a request, so a request can be half refused (#1788, Fable N4).
//   - takeover_term_resampled: a takeover records the coordinator's term after its load, not the one it sampled before, so a term that moved during the load opens the write gate with no takeover for it (#1788, Fable N7).
//   - self_load_never: a pair member's own re-takeover always loads its retain file, losing the writes it acknowledged after its last save (#1801).
//   - self_load_bare_skip: a self-load applies nothing and leaves memory as it is, so the frame reset drops the VAR RETAIN locals (#1801).
//   - self_load_any_store: any store self-loads, a shared ConfigMap and a runtime with no takeover flush included (#1801).
//   - self_load_rereads_store: a self-load reads the store again instead of using the edge's read (#1801, Fable test 9).
//   - self_snapshot_keeps_pending: a self-load's state keeps the substitute starts still being saved, so a refused one becomes active (#1801).
//   - self_load_unreported: a self-load sets neither its report's RetainFromSelf nor RetainOnlyInMemory (#1801).
//   - carry_keeps_own_saved: a carry leaves the own-save flag set, so the next takeover goes on from memory over the peer's carried image (#1801).
//   - own_saved_kept_on_failure: a failed save or load leaves the own-save flag set (#1801).
//   - saver_ignores_term: the saver writes while leading in an earlier term, before this term's takeover (#1801).
//   - own_saved_after_lapse: a save in flight across a takeover that loaded the store sets the own-save flag when it lands, though memory is older than the file (#1801, Fable N1).
//   - self_load_ignores_load_failed: a takeover goes on from memory after a read of the store failed since the last takeover (StreamPosition, a hand-back read) (#1801, Fable N2).
//   - carry_clears_own_saved_late: a carry clears the own-save flag only once its save succeeded, so a carry whose save failed leaves it set (#1801, Fable N3).
//   - self_load_ignores_mark: a self-load does not check the edge's read carries this process's own last save's stream mark (#1801, Fable N4).
//   - self_load_no_kick: a self-load does not nudge the saver, so its values are written only at the next tick (#1801, Fable).
//   - hot_instance_reset_unreported: a hot takeover's report does not name a global instance it reset because the image lacked it (#1661).
//   - takeover_led_at_start: a takeover report's LedAt is the takeover's start, not when it was done, so a pair's time to leading leaves the takeover out.
//   - inout_block_reported: a watch or Locals reports an in-out block pin (the caller's instance for a call, a placeholder between calls) as the callee's own state.
//   - inout_block_retained: retain saves an in-out block pin's placeholder as the callee's state.
//   - takeover_waits_unreported: a takeover report says nothing of what its edge waited for between the election and the takeover.
//   - hot_rebase_per_task: a hot takeover rebases each task from its own copy time, not the image's one leader reference, so a fast task beside a slow one loses the gap (#710 S2b, Fable).
//   - retain_memory_only_forgotten: a hot takeover over an unreadable own store does not say its retained values are only in memory, or a failed save clears it (#710 S2b).
//   - handback_on_readable_store: a takeover asks for a hand-back with its own store readable (#710 S2c-3).
//   - handback_when_hot: a takeover that will go hot asks for a hand-back (#710 S2c-3).
//   - handback_store_bad_forgotten: an edge's failed store read is forgotten once a hand-back closes the gate (#710 S2c-3, Fable M1).
//   - hot_first_scan_true: a hot takeover makes FIRST_SCAN() TRUE (#710 (b)).
//   - takeover_unmarked: a takeover sets no TAKEOVER_SCAN()/HOT_TAKEOVER() and counts nothing (#710 (b)).
//   - takeover_flag_kept: TAKEOVER_SCAN()/HOT_TAKEOVER() stay TRUE past the first scan (#710 (b)).
//   - peer_ready_never_set: PEER_READY() never takes what the pair sets (#710 (b)).
//   - takeover_flag_survives_step_down: a takeover flag a program never scanned after survives a step-down (#710 (b)).
//   - hold_never_starts: a takeover never starts the takeover hold (#710 (b2)).
//   - hold_release_tag_kept: a hold's start leaves a carried TRUE in its release tag (#710 (b2)).
//   - hold_drivers_remember: a hold's start does not make the drivers forget what they sent (#710 (b2)).
//   - hold_safe_unsent: a hold never writes its safe values (#710 (b2)).
//   - hold_not_inherited: a hot takeover from a holding leader does not inherit its hold (#710 (b2)).
//   - hold_age_restarts: an inherited hold's age starts over at the takeover (#710 (b2)).
//   - hold_no_max: a hold never reaches its max (no alarm) (#710 (b2)).
//   - hold_release_tag_writable: a write or a force from outside the program may set the release tag (#710 (b2)).
//   - hold_channel_writes: a channel WRITE goes out while the hold holds (#710 (b2)).
//   - hold_not_imaged: a holding leader's image says it is not holding (#710 (b2)).
//   - hold_release_at_max_ignored: on-max: release never releases at max (#710 (b2), Fable).
//   - hold_replace_unsafe: a driver swapped in during a hold never gets the safe values (#710 (b2), Fable).
//   - hold_channel_held_at_post: a channel WRITE posted while held goes out when it comes due after the release (#710 (b2), Fable).
//   - hold_safe_wait_restarts: every safe re-send restarts the 2 s wait, so retries keep the alarm down (#710 (b2), Fable re-check).
//   - switch_writes_allowed, switch_scans_on, switch_no_wait, switch_ignores_forces,
//     switch_ignores_hold, abort_keeps_switching, resume_ends_switching,
//     takeover_keeps_switching, final_keeps_round: a planned switchover's
//     switching state (#710 d1c, switch.go).
//   - flush_next_tick, catchup_next_tick, edge_wait_blocks_others,
//     leading_term_locks, wait_keeps_lead_sample,
//     beginswitch_reads_snapshot, carry_snapshot_any_wait,
//     save_waits_on_edge, flush_wait_after_start: a takeover edge's
//     same-tick wait for its steps (#710 d1e, stream.go).
//   - retain_initial_members, retain_load_any_member,
//     retain_member_type_converted, retain_members_not_loaded,
//     param_note_every_member, param_every_member,
//     writeset_members_from_store, param_program_member_pending,
//     retain_enum_any_value: an
//     instance's retained
//     memory members and their parameters (#1458 slice 6,
//     instance_retain.go).
//   - sub_quality_ignored, key_hides_root, sub_hides_key: what a driver
//     says about a member below a delivery key, and a key's quality over
//     the root's (#1458 slice 14, rollInstance).
//   - expr_reads_ignore_subs: an expression reading a member takes only
//     its keys' quality, not what the driver said of the member itself.
//   - stall_counts_lead_loss: a main scan that finds the gate shut counts as
//     a stall whatever shut it, so losing the lead raises the alarm (#2096).
//   - stall_entry_gate_uncounted: a stall that only refuses main scans at
//     their start (a slow side task) is not counted (#2096).
//   - stall_one_raises: one stall is reported, not two (#2096).
//   - locals_wait_for_the_scan: Locals takes the program's lock, as it did,
//     so a scan that hangs hangs its readers (#2098).
//   - locals_age_unsaid: StuckScans dates the locals of a hung task at the
//     hang's start, however long before they were read (#2098).
//   - rearm_nothing, rearm_program_writes, rearm_nonstrict, rearm_per_write,
//     rearm_kept_on_standby, rearm_unpushed, rearm_whole_struct,
//     rearm_any_value, rearm_whole_list: an
//     operator's write of the value an output holds, which the next push
//     has the driver send again (rearm.go).
var mutOn = os.Getenv("QUORUM_MUT")

func mutRuntime(name string) bool { return name == mutOn }
