import { cp, mkdir, readdir, rm, stat } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { join } from 'node:path';

const root = fileURLToPath(new URL('../', import.meta.url));
const source = join(root, 'web', 'dist');
const target = join(root, 'internal', 'webui', 'assets');
await stat(join(source, 'index.html'));
await mkdir(target, { recursive: true });
for (const name of await readdir(target)) {
  if (name !== '.keep') await rm(join(target, name), { recursive: true, force: true });
}
await cp(source, target, { recursive: true });
console.log('Web build embedded into internal/webui/assets');
