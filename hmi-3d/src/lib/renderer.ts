// How the view draws on a machine with no graphics card.
//
// A software GL (SwiftShader in a headless Chrome, llvmpipe on a panel PC
// with no GPU driver) paints on the CPU, and a lit scene with a few hundred
// thousand triangles takes seconds a frame there. Multisampling is the
// costliest thing a viewer can do without: on a software GL the view draws
// without it (measured on the epic-bench page, one CPU: the slowest look
// 33 s with it, 28 s without). A real graphics card is untouched, and an app
// that wants smooth edges anyway (a capture, a picture for the docs) says so
// with SceneView's antialias.

import { WebGLRenderer } from 'three';

/** Whether a WebGL renderer string (UNMASKED_RENDERER_WEBGL) is a CPU painter. */
export function isSoftwareRenderer(name: string | null | undefined): boolean {
	return !!name && /swiftshader|llvmpipe|softpipe|software|microsoft basic render/i.test(name);
}

/** The renderer string of this browser's GL, '' when it can't be read. */
export function glRendererName(): string {
	if (typeof document === 'undefined') return '';
	const probe = document.createElement('canvas');
	const gl = (probe.getContext('webgl2') ?? probe.getContext('webgl')) as WebGLRenderingContext | null;
	if (!gl) return '';
	const ext = gl.getExtension('WEBGL_debug_renderer_info');
	const name = ext ? String(gl.getParameter(ext.UNMASKED_RENDERER_WEBGL) ?? '') : '';
	gl.getExtension('WEBGL_lose_context')?.loseContext();
	return name;
}

/**
 * Whether a WebGL 2 context (what three needs) can be made here: no GPU, a
 * driver the browser blocks, or WebGL turned off leave none. True where there
 * is no document to ask. Asked each time, not remembered like softwareGL: a GPU
 * that comes back after a reset is found by the next view.
 */
export function hasWebGL(): boolean {
	if (typeof document === 'undefined') return true;
	const gl = document.createElement('canvas').getContext('webgl2');
	gl?.getExtension('WEBGL_lose_context')?.loseContext();
	return !!gl;
}

let software: boolean | undefined;
/** Whether this browser paints WebGL on the CPU (asked once). */
export function softwareGL(): boolean {
	return (software ??= isSoftwareRenderer(glRendererName()));
}

/**
 * What the view hands WebGLRenderer. On a graphics card these are Threlte's
 * own defaults, exactly (core 8.6.1, context/fragments/renderer.svelte.js:
 * powerPreference 'high-performance', antialias true, alpha true); on a
 * software GL, multisampling is off unless the app chose.
 */
export function rendererOptions(software: boolean, antialias?: boolean): { powerPreference: 'high-performance'; antialias: boolean; alpha: boolean } {
	return { powerPreference: 'high-performance', antialias: antialias ?? !software, alpha: true };
}

/** The renderer the view's <Canvas> makes (the pixel ratio is Threlte's own: the window's). */
export function createRenderer(canvas: HTMLCanvasElement, antialias?: boolean): WebGLRenderer {
	return new WebGLRenderer({ canvas, ...rendererOptions(softwareGL(), antialias) });
}

/**
 * Draw again when the browser gives the GL back after losing it (a driver
 * reset, a GPU switch, a tab starved of memory). three sets the context up
 * again on its own and draws nothing; Threlte draws only when something
 * changed, so a screen with nothing changing would stay blank. Returns the
 * teardown.
 */
export function redrawOnRestore(canvas: Pick<EventTarget, 'addEventListener' | 'removeEventListener'>, invalidate: () => void): () => void {
	canvas.addEventListener('webglcontextrestored', invalidate);
	return () => canvas.removeEventListener('webglcontextrestored', invalidate);
}
