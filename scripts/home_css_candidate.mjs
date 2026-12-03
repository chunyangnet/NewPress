// Optional, explicit CSS substitution for offline compiler comparisons.
// Production requests and normal browser acceptance do not use this path.
import { createHash } from 'node:crypto';
import { readFile, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';

export async function homeCSSCandidate(directory) {
  const candidate = process.env.NEWPRESS_HOME_CSS_CANDIDATE;
  const files = new Map();
  if (!candidate) return files;
  const sources = [];
  for (const name of ['chunnel-home', 'chunnel-home-consent', 'chunnel-home-reading', 'chunnel-home-reading-consent',
    'chunnel-home-glass', 'chunnel-home-glass-consent', 'chunnel-home-glass-reading', 'chunnel-home-glass-reading-consent']) {
    const path = resolve(candidate, name + '.css'), body = await readFile(path);
    files.set(name + '.css', body);
    sources.push({ path, sha256: createHash('sha256').update(body).digest('hex') });
  }
  await writeFile(resolve(directory, 'css-candidate.json'), JSON.stringify({ sources }, null, 2) + '\n');
  return files;
}
