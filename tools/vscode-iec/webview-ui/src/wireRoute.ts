// The lane a backward (feedback) FBD wire takes: out of the source, down to a
// horizontal run, back past the target's left and into the pin. The editor's
// edge, the diagram export and the network frames (layout.ts) all ask here,
// so a frame holds the wire that is drawn.

export type Box = { x: number; y: number; w: number; h: number };

/** (sx, sy) the source pin, (endX, ty) where the wire ends at the target,
 * lane the wire's stagger index. The run drops just below whatever it would
 * cross: it starts under the lower end and is pushed past each rect in the
 * way. ox and ix are the two vertical runs, ly the horizontal one. */
export function backwardRoute(
	sx: number,
	sy: number,
	endX: number,
	ty: number,
	lane: number,
	rects: Iterable<Box>
): { ox: number; ix: number; ly: number } {
	const ox = sx + 14 + lane * 6;
	const ix = endX - 14 - lane * 6;
	const lo = Math.min(ix, ox);
	const hi = Math.max(ix, ox);
	const boxes = [...rects];
	let ly = Math.max(sy, ty) + 18 + lane * 10;
	for (let guard = 0; guard < 50; guard++) {
		let pushed = false;
		for (const r of boxes) {
			if (r.x < hi && r.x + r.w > lo && ly >= r.y - 6 && ly <= r.y + r.h + 6) {
				ly = r.y + r.h + 10 + lane * 6;
				pushed = true;
			}
		}
		if (!pushed) break;
	}
	return { ox, ix, ly };
}
