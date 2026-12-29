// The Pump renders the golden file holds: both looks, running and stopped,
// default and odd sizes.
export const CASES = {
	stopped: { label: 'P-101' },
	running: { running: true, speedPct: 100, label: 'P-101' },
	realStopped: { look: 'realistic', label: 'P-101' },
	realRunning: { look: 'realistic', running: true, speedPct: 60 },
	small: { running: true, speedPct: 40, width: 60 },
	tall: { width: 200, height: 260 }
};
