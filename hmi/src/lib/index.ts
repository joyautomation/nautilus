// @joyautomation/nautilus-hmi — the HMI/digital-twin component layer of
// nautilus. SvelteKit + SSE, token-themed, runtime-agnostic.

// Visual / operator components
export { default as Tank } from './components/Tank.svelte';
export { default as Heater } from './components/Heater.svelte';
export { default as Motor } from './components/Motor.svelte';
export { default as Conveyor } from './components/Conveyor.svelte';
export { default as Loop } from './components/Loop.svelte';
export { default as LoopFaceplate } from './components/LoopFaceplate.svelte';
export { default as LevelTank } from './components/LevelTank.svelte';
export { default as Gauge } from './components/Gauge.svelte';
export { default as ScaleBar } from './components/ScaleBar.svelte';
export type { ScaleBand } from './components/ScaleBar.svelte';
export { default as Trend } from './components/Trend.svelte';
export { default as TrendChart } from './components/TrendChart.svelte';
export { default as Pump } from './components/Pump.svelte';
export { default as PeristalticPump } from './components/PeristalticPump.svelte';
export { default as Valve } from './components/Valve.svelte';
export { default as Pipe } from './components/Pipe.svelte';
export { setStyle, resolveOptions, optionSources, globalCss, STYLE_KINDS, STYLE_ROLES, STATE_ROLES, KIT_OPTIONS, PROJECT_OPTIONS } from './style.js';
export type { StyleData, StyleOption, OptionSource } from './style.js';
export { default as StatusPill } from './components/StatusPill.svelte';
export { default as ReadoutRow } from './components/ReadoutRow.svelte';
export { default as Sparkline } from './components/Sparkline.svelte';
export { sparklineDomain, sparklineMetrics, sparklineGeometry } from './sparkline.js';
export type {
	SparklineDomain,
	SparklineMetrics,
	SparklinePoint,
	SparklineGeometry,
	SparklineGeometryOptions
} from './sparkline.js';
export { isThresholdActive, resolveYLabel } from './trendchart.js';
export { default as Histogram } from './components/Histogram.svelte';
export { default as NumberField } from './components/NumberField.svelte';
export { default as ScanDiagnostics } from './components/ScanDiagnostics.svelte';
export { default as ThemeSwitch } from './components/ThemeSwitch.svelte';
export { default as MotionSwitch } from './components/MotionSwitch.svelte';

// Driver / connection monitoring (EtherNet/IP field driver, Sparkplug B
// publisher) — feed from GET /api/drivers or frame.drivers.
export { default as ConnectionBadge } from './components/ConnectionBadge.svelte';

// Legacy-symbol chrome: a raster symbol library (Ignition, FactoryTalk, WinCC)
// with SCADA state decoration around it, and the one-line device status bar
// those packages tile by the hundred.
export { default as EquipSymbol } from './components/EquipSymbol.svelte';
export { default as StatusRow } from './components/StatusRow.svelte';
export type { RowState } from './components/StatusRow.svelte';

// Schematic glyphs — SVG `<g>` primitives for a network/P&ID view you lay out
// yourself. Drop them inside your own `<svg>`.
export { default as TankGlyph } from './components/TankGlyph.svelte';
export { default as PumpGlyph } from './components/PumpGlyph.svelte';
export { default as ValveGlyph } from './components/ValveGlyph.svelte';
export { default as FlowLink } from './components/FlowLink.svelte';

// Process mimic: a P&ID-style graphic as data (*.mimic.json) rendered live —
// the spatial parts of an HMI; screens/routing stay ordinary SvelteKit.
export { default as Mimic } from './components/Mimic.svelte';
// The panel a click on a mimic's equipment opens (its `panel`): readings
// with sparklines, setpoints, commands, beside the drawing.
export { default as EquipmentPanel } from './components/EquipmentPanel.svelte';
export { sampleTag, tagHistory, HISTORY_SAMPLES } from './taghistory.svelte.js';

// Coordinate canvas: a fixed, scaled plane of absolutely-placed symbols — the
// shape every legacy HMI screen has. Bring your own spec and component
// registry; see ./canvas.ts.
export { default as CoordinateCanvas } from './components/CoordinateCanvas.svelte';
export { CONTAINER_TYPES, inlineStyle, flexStyle, walkSpec } from './canvas.js';
export type { CanvasSpec, CanvasNode, CanvasRegistry } from './canvas.js';

// Write-back controls. All three take an injected `write(name, value)` that
// resolves to `null` on success or a refusal reason — `RealtimeClient.writeTag`
// satisfies it directly, and so does any other transport.
export { default as WriteNumber } from './components/WriteNumber.svelte';
export { default as WriteToggle } from './components/WriteToggle.svelte';
export { default as OffPage } from './components/OffPage.svelte';
export { routePipes, ROUTE_GRID, ROUTE_CLEAR, ROUTE_BEND, ROUTE_CROSS, ROUTE_NEAR, type RouteJob, type RouteEnd, type RouteInput, type RouteResult } from './route.js';
export { default as SetpointGroup } from './components/SetpointGroup.svelte';
export { default as CommandButton } from './components/CommandButton.svelte';

// Faceplates: the popup a mimic click opens (chrome + tab bar; compose the
// content from StatusPill / NumberField / Gauge / your own markup).
export { default as Faceplate } from './components/Faceplate.svelte';
export { default as Tabs } from './components/Tabs.svelte';

// `FaceplateShell` is the STANDARD faceplate container — one layout for every
// equipment family (header with quality chip · state strip · hero · tabs incl.
// a standard Sim tab · footer action row), hosted either as a modal or as a
// full page from one prop. `Faceplate` remains the bare chrome underneath it.
export { default as FaceplateShell } from './components/FaceplateShell.svelte';

// The card a schematic becomes when the screen is too narrow to hold it: one
// tap target per piece of equipment, quality carried on the border.
export { default as EquipmentCard } from './components/EquipmentCard.svelte';
export type { CardValue, CardChip } from './components/EquipmentCard.svelte';

// Quality-aware value primitives. `ValueText` is the one place a number an
// operator reads gets rendered, and the one place it gets qualified.
export { default as ValueText } from './components/ValueText.svelte';
export { default as StateChip } from './components/StateChip.svelte';
export type { ChipKind } from './components/StateChip.svelte';
export { default as QualityBadge } from './components/QualityBadge.svelte';
export {
	STATUS_META,
	valueStatus,
	isWritable,
	formatValue,
	formatAge,
	tagQuality,
	commandQuality,
	worstStatus,
	driversDown
} from './quality.js';
export type { ValueStatus, StatusMeta, StatusInput, FormatOptions, FormattedValue } from './quality.js';
// A task that is not completing its scan (`frame.stuck`): a page banner, and
// the STALE indication for that task's locals.
export { default as StuckBanner } from './components/StuckBanner.svelte';
export { stuckLines, localStatus, clockTime } from './stuck.js';
export type { LocalStatus } from './stuck.js';
export { default as DriverStatusCard } from './components/DriverStatusCard.svelte';
export { default as DriverStatusPanel } from './components/DriverStatusPanel.svelte';

// Alarms — ISA-18.2 state, active/journal views, ack/shelve, fed from the
// `alarm/` package's GET /api/alarms*, POST /api/alarms/{ack,shelve,unshelve}
// and the stream frame's `alarms` summary. contract: docs/design/alarms.md
export { default as AlarmBanner } from './components/AlarmBanner.svelte';
export { default as AlarmTable } from './components/AlarmTable.svelte';
export { default as AlarmJournal } from './components/AlarmJournal.svelte';
export { default as ChatterBadge } from './components/ChatterBadge.svelte';
export { default as ChatterShelveDialog } from './components/ChatterShelveDialog.svelte';
export { default as AlarmTuning } from './components/AlarmTuning.svelte';
export { default as FloodBanner } from './components/FloodBanner.svelte';
export { default as AckButton, worstFirst, ackLine } from './components/AckButton.svelte';
export { AlarmClient, createAlarmClient, shouldRefetch, PRIORITY_ORDER, PRIORITY_META, PRIORITY_SIGN, STATE_META, DEFAULT_SHELVE_TIMES_S } from './alarms.svelte.js';
// Substitute values (#707) — GET/POST/DELETE /api/substitutes. The client owns
// the contract (requestId per action, unknown outcome, 409, kept:false).
export { default as SubstitutesPanel } from './components/SubstitutesPanel.svelte';
export { default as PortParameters } from './components/PortParameters.svelte';
export { SubstituteClient, SubstituteSession, failureText, keptText, formatRemaining, unacked, validateStart } from './substitutes.js';
export type { SubstituteEntry, SubstituteRule, SubstituteList, SubstituteLapse, SubstituteResult, PendingStart, SubstituteFailure } from './substitutes.js';

// IO-Link device parameters (#705) — /api/iolink/{port}/params. The client owns
// the contract (a refused write changed nothing; an uncertain one is neither a
// failure nor a success) and PortParameters only renders its answers.
export { PortParamClient, canRead, canWrite, valueLabel, identityTone, identityText, parseInput, failureText as paramFailureText } from './iolink.js';
export type { ParamInfo, ParamList, ParamAnswer, ParamResult, ParamFailure, ParamValueName } from './iolink.js';
export { default as AlarmSign } from './components/AlarmSign.svelte';
export type {
	Priority,
	AlarmState,
	AlarmInstance,
	AlarmBrief,
	AlarmSummary,
	AlarmChatter,
	AlarmAdvice,
	AlarmAdviceAnswer,
	AlarmFlood,
	AlarmFloodBrief,
	AlarmFloodGroup,
	AlarmEvent,
	AlarmEventKind,
	AlarmJournalFilter,
	AlarmJournalResult,
	AlarmClientOptions,
	FrameWithAlarms,
	PrioritySign
} from './alarms.svelte.js';

// App-shell primitives: icons, menus, navigation, dialogs, toasts — the
// chrome around the process graphics, themed as siblings of the components
// above rather than a bolted-on UI library.
export { default as Icon } from './components/Icon.svelte';
export { icons } from './icons.js';
export type { IconDef, IconName } from './icons.js';
export { default as Button } from './components/Button.svelte';
export { default as MenuBar } from './components/MenuBar.svelte';
export { default as DropdownMenu } from './components/DropdownMenu.svelte';
export type { MenuItem, MenuBarMenu } from './menu.js';
export { default as Nav } from './components/Nav.svelte';
export { default as Modal } from './components/Modal.svelte';
// The edge panel a dock becomes below the shell's breakpoint: left/right/
// bottom, native <dialog> underneath (focus trap, Escape, top layer).
export { default as Drawer } from './components/Drawer.svelte';
export { default as Toast } from './components/Toast.svelte';
export { toast } from './toast.svelte.js';
export type { ToastEntry } from './toast.svelte.js';

// Confirmation: one dialog, mounted once, for every irreversible or
// plant-affecting action. `confirm()` is promise-based, so a call site reads
// `if (await confirm({…})) …` and cannot forget to ask.
export { default as ConfirmDialog } from './components/ConfirmDialog.svelte';
export { confirm, confirmState, askPassword } from './confirm.svelte.js';
export { createConfirmQueue, splitItems, getOperator, setOperator, recordedAs, DEFAULT_MAX_ITEMS } from './confirm.js';
export type { ConfirmOptions, ConfirmRequest, ConfirmQueue, QueueOptions } from './confirm.js';
export { default as Tooltip } from './components/Tooltip.svelte';
export { default as AppShell } from './components/AppShell.svelte';

// Component catalog: the storybook route pair every deployment wants and none
// should write twice. The REGISTRY stays in the app (its symbols, its process
// systems); the kit ships the shape and the two screens. A story whose
// component reads live data has no static preview and says so — see
// ./catalog.ts.
export { default as CatalogIndex } from './components/CatalogIndex.svelte';
export { default as CatalogEntry } from './components/CatalogEntry.svelte';
export {
	allStories,
	filterGroups,
	findStory,
	formatProps,
	isPreviewable,
	neighbors,
	previewVariant,
	storyCount
} from './catalog.js';
export type { Story, Variant, StoryGroup, FormatPropsOptions } from './catalog.js';

// Sign-in, elevation and a standby's referral (#708). `createAuth()` once in
// the root layout (beside <ConfirmDialog/>, which asks for the password)
// installs its fetch for every kit client. The controller decides every
// request: what the kit greys out for a role is a convenience, never the
// control.
export { AuthClient, createAuth, currentAuth } from './auth.svelte.js';
export { can, areaMatch, pathMatch, tagOf, deniedReason, whoIs } from './areas.js';
export type { AuthOptions } from './auth.svelte.js';
export {
	AuthSession,
	refusalMessage,
	wantsElevation,
	standbyLeader,
	leaderTarget,
	mayFollow,
	signInHref,
	holdsAnywhere,
	needsPassword,
	clockSkew,
	FOLLOW_GUARD_MS,
	providerElevation,
	providerTarget,
	signedInName,
	signInLink,
	confirmsAtProvider
} from './auth.js';
export type { Me, MeSession, Referral, PasswordAsk, ProviderAsk, AuthDeps } from './auth.js';
export { kitFetch, setKitFetch } from './kitfetch.js';
export { passwordState } from './auth.js';
export { deniedFor, asksPassword } from './auth.svelte.js';
export type { AuthView } from './authview.js';
export { default as AccountChip } from './components/AccountChip.svelte';
export { default as PushCard } from './components/PushCard.svelte';
export { default as NotesPanel } from './components/NotesPanel.svelte';
export { default as ShiftLog } from './components/ShiftLog.svelte';
export { default as NotesIndex } from './components/NotesIndex.svelte';
export { NotesClient, DraftKeeper, classifyFailure, notKeptText, canChange, groupByDay, dayKey, targetLabel, targetKey } from './notes.js';
export type { Note, NoteTarget, NoteTargetKind, NoteRevision, NoteQuery, NoteAnswer, NoteOutcome, SupersededHistory, DayGroup, DraftStorage } from './notes.js';
export { default as CheckoutPage } from './components/CheckoutPage.svelte';
export { default as CheckoutBanner } from './components/CheckoutBanner.svelte';
export { default as CameraPanel } from './components/CameraPanel.svelte';
export { CameraClient, formatBps, camerasFor, watchingText, nextState as cameraNext, ptzMove, LIVE_CAPTION, LIVE_LIMIT, PTZ_HOLD_MS, PTZ_NUDGE_MS } from './camera.js';
export { default as PtzPad } from './components/PtzPad.svelte';
export { default as VirtualCamera } from './components/VirtualCamera.svelte';
export { drawTestPattern } from './testpattern.js';
export { playHls, parsePlaylist, codecFromInit, nextSegments, bufferTrim, liveSeek, BitrateMeter } from './hls.js';
export type { HlsPlaylist, HlsSegment, HlsHandle, HlsOptions } from './hls.js';
export type { Camera, CameraMode, CameraState, CameraEvent, PtzPreset, PtzCommand, PtzResult, PtzDirection } from './camera.js';
export { SnapshotClient, parseSnaps, thumbSplit, NO_SNAP_VIEW } from './alarmsnaps.js';
export type { AlarmSnap, SnapResult, SnapState } from './alarmsnaps.js';
export { CheckoutClient, FORCE_SECONDS, forceValue, canIn, offersForce, countdown, clock, forceBanner, resultLine, needsNote, runLinks, offersSeal, SEAL_NOTICE } from './checkout.js';
export type { CheckoutPoint, CheckoutResult, CheckoutRun, CheckoutRunView, CheckoutView, CheckoutForce, CheckoutAnswer, CountdownState, Progress as CheckoutProgress, PointKind } from './checkout.js';
export { PushClient, pushState, readPushEnv, realPushBrowser, enablePush, disablePush, endpointId, keyBytes } from './push.js';
export type { PushDevice, PushEnv, PushState, PushStateKind, PushBrowser, PushSub, EnableResult } from './push.js';
export { default as ReferralBanner } from './components/ReferralBanner.svelte';
// The audit journal (#709): GET /api/audit, read and shown.
export { default as AuditTable } from './components/AuditTable.svelte';
export { AuditClient, auditQuery, changeText, changeRaw, actorText } from './audit.js';
export type { AuditEntry, AuditFilter, AuditAnswer, AuditClientOptions } from './audit.js';
export type { Fetch } from './kitfetch.js';

// Realtime client (generic over the frame shape)
export { RealtimeClient, createRealtimeClient, TrendBuffer } from './realtime.svelte.js';
export type { RealtimeOptions, FrameSource } from './realtime.svelte.js';

// Trends: live off the stream, backfilled from the historian.
export { useTrend } from './trend.svelte.js';
export type { UseTrendOptions } from './trend.svelte.js';
export { fetchHistory, historyAvailable, mergeHistory } from './history.js';
export type { HistoryOptions, HistoryResult } from './history.js';

// Reading a frame's tag map — dotted struct paths, and enumerating what a
// runtime actually publishes (for a tag picker that can't offer a dead tag).
export { tagAt, numAt, boolAt, hasTagAt, numericLeaves } from './tags.js';
export type { TagTree, NumericLeaf } from './tags.js';
// Declaring a SUBSET of them: packing a screen's tag list into the handful of
// glob patterns one `?tags=` subscription accepts.
export {
	MAX_TAG_PATTERNS,
	NO_TAGS,
	mergeTagPatterns,
	packTagPatterns,
	tagPatternMatches,
	tagInPatterns
} from './tags.js';

// Theme / motion preference stores
export { theme } from './theme.svelte.js';
export type { Theme } from './theme.svelte.js';
export { motion } from './motion.svelte.js';
export type { Motion } from './motion.svelte.js';

// Helpers & types
export { tempColor } from './color.js';
export { tracks, fitBox } from './layout.js';
export { builtinParts, tankGeometry, valveGeometry, pumpGeometry } from './drawings.js';
export type { TankShape } from './drawings.js';
export type { Track, Span } from './layout.js';
export {
	pointsToPath,
	resolveBindings,
	orthogonalPoints,
	routedPoints,
	inferPortDir,
	resolvedPortDir,
	resolveRuntimePorts,
	resolvePipeEndpoints,
	brokenPipes,
	autoRoutes,
	isPipeEnd,
	pipeCrossings,
	pipeTees,
	TEE_NEAR,
	CROSSED_MANY,
	CROSSING_CLEAR,
	expandUnits,
	portAbsolute,
	partRect,
	makeGetPort,
	BUILTIN_PORTS,
	MIMIC_LOOKS,
	PORT_STUB,
	attachPipeEnds,
	connectPorts,
	panelFor,
	labelState
} from './mimic.js';
export type {
	MimicDoc,
	MimicEquipment,
	MimicPipe,
	MimicLabel,
	MimicPanel,
	MimicLabelState,
	MimicPanelReading,
	MimicPanelSetpoint,
	MimicUnit,
	MimicPort,
	MimicLook,
	PartRect,
	MimicPipeAnchor,
	PortDir,
	EquipmentBox,
	ResolvedPort,
	BrokenPipe,
	PipeCrossing,
	PipeTee,
	GetPort,
	PipeEndpoints,
	AttachOptions,
	AttachReport,
	FreePipeEnd,
	ConnectOptions,
	ConnectReport,
	ConnectedPort,
	SkippedPort
} from './mimic.js';
export type {
	TrendPoint,
	TrendPen,
	TrendThreshold,
	StatusKind,
	Quality,
	ScanStats,
	NautilusFrame,
	TagMeta,
	InstanceMeta,
	InstanceMemberMeta,
	ControllerMeta,
	DriverStatus,
	DriverState,
	DriverMetric,
	DriverDevice,
	NavItem,
	NavSection
} from './types.js';

// Theme tokens live in ./theme.css — import it once in your app:
//   import '@joyautomation/nautilus-hmi/theme.css';
// The house faces (Space Grotesk / IBM Plex Mono / Righteous), self-hosted via
// @fontsource, are the optional sibling — theme.css only NAMES the families:
//   import '@joyautomation/nautilus-hmi/fonts.css';

// Setpoint parameters kept in step with Git (#718): GET /api/parameters with a
// drift badge, and "use the repo value" through POST /api/parameters/import.
export { default as ParameterList } from './components/ParameterList.svelte';
export { ParametersClient, driftBadge, drifted, rangeText, takeRepoSet, takeRepo, valueText, refusedText } from './parameters.js';
export type { Parameter, DriftState, WriteBack, ImportResult, ImportAnswer, ParametersAnswer, ParametersClientOptions, TakeOutcome } from './parameters.js';

// What the alarm history shows for a paging (notify) row, and the kinds that fetch them (#616).
export { chatterBadge, chatterText, floodText, groupsText, spanText, seenWhenText, chatteringIds, delaysText, adviceLine, focusSplit, reasonProblem, SHELVE_REASON_MAX, SHELVE_SUGGEST_S, detectionEvent, detectionOutcome } from './alarmchatter.js';
export { DETECTION_KINDS, STATE_KINDS, journalKinds, visibleKind, pagingEvent, pagingOutcome } from './alarmjournal.js';
export {
	OOS_MAX_SECONDS,
	OOS_DURATIONS_S,
	suppressionBadge,
	badgeText,
	soonestFirst,
	timeLeft,
	equipmentChoices,
	checkOutOfService,
	takeOutOfService,
	returnToService,
	listOutOfService,
	type OutOfService,
	type SuppressionBadge
} from './outofservice.js';
export { default as OutOfServiceBadge } from './components/OutOfServiceBadge.svelte';
export { default as OutOfServicePanel } from './components/OutOfServicePanel.svelte';
export {
	DEFAULT_TREND_MAX,
	assetTitle,
	assetTags,
	assetAlarms,
	assetSlug,
	assetGroups,
	areaRows,
	indexAssets,
	assetFromEquipment,
	outsideLimits,
	trendTags,
	writableTags,
	tagValue,
	hasTag,
	scaled,
	unscaled,
	type AssetDescriptor,
	type AreaDescriptor,
	type AreaRow
} from './asset.js';
export { default as AssetPage } from './components/AssetPage.svelte';
export { default as AreaPage } from './components/AreaPage.svelte';
