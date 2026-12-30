// The Valve renders the golden file holds: both looks, closed, travelling and
// open, default and odd sizes.
export const CASES = {
	closed: { label: 'XV-101' },
	open: { openPct: 100, label: 'XV-101' },
	half: { openPct: 50 },
	realClosed: { look: 'realistic', label: 'XV-101' },
	realOpen: { look: 'realistic', openPct: 100 },
	small: { openPct: 100, width: 45 },
	long: { width: 200, height: 80 }
};
