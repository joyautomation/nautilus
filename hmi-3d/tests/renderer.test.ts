// Which GL strings are a CPU painter: the view draws them cheaper.
//
//	npm test
import { describe, expect, it } from './harness.js';
import { isSoftwareRenderer } from '../src/lib/renderer.js';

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
