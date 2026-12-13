import { execFileSync } from 'node:child_process';
import { serverBinary, repoRoot } from './server.ts';

// Builds the program that serves toolrack to the tests, once per run.
export default function globalSetup() {
  if (!process.env.TEST_DATABASE_URL) {
    throw new Error('TEST_DATABASE_URL is not set: run the browser tests with `mise run test:e2e`');
  }
  execFileSync('go', ['build', '-o', serverBinary, './scripts/e2eserver'], {
    cwd: repoRoot,
    stdio: 'inherit',
  });
}
