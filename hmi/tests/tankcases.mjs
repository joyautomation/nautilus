// The Tank renders the golden file holds: both looks, the three shapes, marks,
// ranges and an alarm.
export const CASES = {
	empty: { levelPct: 0, label: 'LT-101' },
	half: { label: 'LT-101' },
	full: { levelPct: 100, alarm: true },
	realistic: { look: 'realistic', levelPct: 40, label: 'LT-101' },
	open: { shape: 'open', levelPct: 40 },
	pit: { shape: 'pit', look: 'realistic', levelPct: 40 },
	marked: {
		levelPct: 85,
		scale: false,
		height: 300,
		marksSide: 'right',
		marks: [{ label: 'High', value: 80, alarm: true }, { label: 'Low', value: 20, alarm: 'low' }],
		ranges: [{ label: 'Lead', on: 60, off: 30 }]
	}
};
