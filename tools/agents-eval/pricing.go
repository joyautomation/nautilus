package main

import "strings"

// Token prices in USD per million tokens, used only to cross-check the cost
// Claude Code reports for a trial (total_cost_usd). They are NOT used to
// replace it. Source: Anthropic's published API pricing, as last checked
// 2026-12-05 for the Haiku, Sonnet and Opus families; a model generation
// priced differently makes the cross-check drift, so refresh the table
// when the check starts to flag a whole condition. Cache write is the
// 5-minute rate.
type tokenPrice struct{ In, CacheRead, CacheWrite, Out float64 }

var priceByFamily = map[string]tokenPrice{
	"haiku":  {1, 0.10, 1.25, 5},
	"sonnet": {3, 0.30, 3.75, 15},
	"opus":   {5, 0.50, 6.25, 25},
}

// costGapFactor: the report flags a trial whose reported cost and
// token-recomputed cost differ by more than this factor either way.
const costGapFactor = 2.0

// Tokens is a trial's token use, summed over its distinct model replies.
type Tokens struct {
	Input      int64 `json:"input"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	Output     int64 `json:"output"`
}

// recomputeCost prices t at model's list price; ok is false for a model
// whose family is not in the table.
func recomputeCost(model string, t Tokens) (usd float64, ok bool) {
	m := strings.ToLower(model)
	for fam, p := range priceByFamily {
		if strings.Contains(m, fam) {
			return (float64(t.Input)*p.In + float64(t.CacheRead)*p.CacheRead +
				float64(t.CacheWrite)*p.CacheWrite + float64(t.Output)*p.Out) / 1e6, true
		}
	}
	return 0, false
}

// costGap reports whether reported and recomputed differ by more than
// costGapFactor.
func costGap(reported, recomputed float64) bool {
	if recomputed <= 0 || reported <= 0 {
		return recomputed > 0 || reported > 0
	}
	r := reported / recomputed
	return r > costGapFactor || r < 1/costGapFactor
}
