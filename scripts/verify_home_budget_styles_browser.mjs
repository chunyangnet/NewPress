// Run the existing full computed-style comparison against an explicit baseline.
import { spawnSync } from 'node:child_process';
import { resolve } from 'node:path';
if (!process.env.NEWPRESS_HOME_CSS_BASELINE) throw new Error('Set NEWPRESS_HOME_CSS_BASELINE to the saved baseline directory.');
const args = [resolve('scripts/verify_home_overlay_styles_browser.mjs'), process.argv[2], resolve(process.env.NEWPRESS_HOME_CSS_BASELINE)];
if (process.argv[3]) args.push(process.argv[3]);
const result = spawnSync(process.execPath, args, { stdio: 'inherit' });
if (result.error) throw result.error;
process.exitCode = result.status ?? 1;
