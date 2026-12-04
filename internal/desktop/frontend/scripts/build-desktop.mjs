import { execFileSync } from 'node:child_process';
import { mkdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const repository = fileURLToPath(new URL('../../../..', import.meta.url));
const windows = process.env.GOOS ? process.env.GOOS === 'windows' : process.platform === 'win32';
mkdirSync(new URL('../../../../bin', import.meta.url), { recursive: true });
execFileSync('go', ['build', '-o', windows ? 'bin/morphnet.exe' : 'bin/morphnet', './cmd/client'], {
  cwd: repository,
  stdio: 'inherit',
});
