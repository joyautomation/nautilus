package hmicheck

// The rule of each warning about how a screen looks. A project switches one
// off by these IDs (check: disable:, or @allow in the screen's own file), so
// one is never renamed or reused. Errors have none: they are never silenced.
const (
	RuleUnroutedPipe    = "render/unrouted-pipe"
	RuleCrossedPipe     = "render/crossed-pipe"
	RuleOutsideDrawing  = "render/outside-drawing"
	RuleDrawingScrolls  = "render/drawing-scrolls"
	RuleSmallDrawing    = "render/small-drawing"
	RulePipeThroughText = "render/pipe-through-text"
	RuleBelowFold       = "render/below-fold"
	RuleContrast        = "render/contrast"
	RuleSmallText       = "render/small-text"
	RuleOverlap         = "render/overlap"
	RuleSideways        = "render/sideways"
)

// WarningRules is every one of them.
var WarningRules = []string{
	RuleUnroutedPipe, RuleCrossedPipe, RuleOutsideDrawing, RuleDrawingScrolls,
	RuleSmallDrawing, RulePipeThroughText, RuleBelowFold, RuleContrast,
	RuleSmallText, RuleOverlap, RuleSideways,
}
