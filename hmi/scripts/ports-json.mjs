// Writes dist/ports.json from BUILTIN_PORTS, after svelte-package: the kit's
// symbols and their pipe ports as data, which naut (Go) reads for
// `naut hmi copy`.
import { writeFile } from 'node:fs/promises';
import { BUILTIN_PORTS } from '../dist/mimic.js';

await writeFile(new URL('../dist/ports.json', import.meta.url), JSON.stringify(BUILTIN_PORTS, null, '\t') + '\n');
