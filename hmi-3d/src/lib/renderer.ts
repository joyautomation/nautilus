// How the view draws on a machine with no graphics card.
//
// A software GL (SwiftShader in a headless Chrome, llvmpipe on a panel PC
// with no GPU driver) paints on the CPU, and a lit scene with a few hundred
// thousand triangles takes seconds a frame there: the page answers nothing
// else meanwhile (naut check saw a scene take 100 s to look at). Edges
// smoothed by multisampling and a pixel for every pixel of the window are
// the two costs a viewer can do without, so on a software GL the view
// draws without the first and at half size for the second (the browser
// stretches the canvas). A real graphics card is untouched.

import { WebGLRenderer } from 'three';

/** Pixel ratio of the canvas on a software GL: a quarter of the pixels. */
export const SOFTWARE_DPR = 0.5;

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

let software: boolean | undefined;
/** Whether this browser paints WebGL on the CPU (asked once). */
export function softwareGL(): boolean {
	return (software ??= isSoftwareRenderer(glRendererName()));
}

/** The renderer the view's <Canvas> makes: Threlte's own, minus multisampling on a software GL. */
export function createRenderer(canvas: HTMLCanvasElement): WebGLRenderer {
	return new WebGLRenderer({ canvas, powerPreference: 'high-performance', antialias: !softwareGL(), alpha: true });
}

/** The canvas's pixel ratio: the window's, or half a pixel per pixel on a software GL. */
export function canvasDpr(): number | undefined {
	return softwareGL() ? SOFTWARE_DPR : undefined;
}
