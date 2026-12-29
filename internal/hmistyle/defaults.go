package hmistyle

// ColourDefaultDraws reports whether a colour option's default is one the kit
// draws: a role, a {dark, light} pair, or one bare hex (which only a default
// may be). No default is fine.
func ColourDefaultDraws(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		_, role := roles["dark"][x]
		return role || isHex(x)
	case map[string]any:
		for _, theme := range themes {
			if h, ok := x[theme].(string); !ok || !isHex(h) {
				return false
			}
		}
		return true
	}
	return false
}
