// Which GL strings are a CPU painter: the view draws them cheaper.
//
//	npm test
import { describe, expect, it } from './harness.js';
import { hasWebGL, isSoftwareRenderer, redrawOnRestore, rendererOptions } from '../src/lib/renderer.js';

describe('hasWebGL', () => {
	it('is true where there is no document to ask', () => {
		expect(hasWebGL()).toBe(true);
	});
});

describe('isSoftwareRenderer', () => {
	it('knows the software GLs a headless browser and a GPU-less PC use', () => {
		expect(isSoftwareRenderer('ANGLE (Google, Vulkan 1.3.0 (SwiftShader Device (Subzero) (0x0000C0DE)), SwiftShader driver)')).toBe(true);
		expect(isSoftwareRenderer('llvmpipe (LLVM 15.0.7, 256 bits)')).toBe(true);
		expect(isSoftwareRenderer('ANGLE (Microsoft, Microsoft Basic Render Driver Direct3D11 vs_5_0 ps_5_0)')).toBe(true);
	});
	it('leaves a graphics card alone, and an unreadable name', () => {
		expect(isSoftwareRenderer('ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0)')).toBe(false);
		expect(isSoftwareRenderer('Mesa Intel(R) UHD Graphics 620 (KBL GT2)')).toBe(false);
		expect(isSoftwareRenderer('')).toBe(false);
		expect(isSoftwareRenderer(undefined)).toBe(false);
	});
});

describe('what the view asks of the GL', () => {
	it("on a graphics card, is Threlte's own renderer", () => {
		// threlte core 8.6.1, context/fragments/renderer.svelte.js: the
		// default renderer. No dpr is passed, so Threlte's own applies: the
		// window's ratio, followed as the window changes screen.
		expect(rendererOptions(false)).toEqual({ powerPreference: 'high-performance', antialias: true, alpha: true });
	});
	it('on a software GL, drops multisampling and nothing else', () => {
		expect(rendererOptions(true)).toEqual({ powerPreference: 'high-performance', antialias: false, alpha: true });
	});
	it('lets the app choose, on either', () => {
		expect(rendererOptions(true, true).antialias).toBe(true);
		expect(rendererOptions(false, false).antialias).toBe(false);
	});
});

describe('redrawOnRestore', () => {
	it('draws when the GL comes back, and stops when torn down', () => {
		const target = new EventTarget();
		let draws = 0;
		const off = redrawOnRestore(target, () => draws++);
		target.dispatchEvent(new Event('webglcontextlost'));
		expect(draws).toBe(0);
		target.dispatchEvent(new Event('webglcontextrestored'));
		expect(draws).toBe(1);
		off();
		target.dispatchEvent(new Event('webglcontextrestored'));
		expect(draws).toBe(1);
	});
});
