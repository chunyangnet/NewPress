// Only this manifest owns migrated browser entries. Builds never modify it.
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { resolve } from 'node:path';
import { build } from 'esbuild';
import { minify as compressJavaScript } from 'terser';
import { minifyHomeJavaScript } from './home_js_minify.mjs';

export const frontendRoot = fileURLToPath(new URL('../', import.meta.url));
export const frontendEntries = JSON.parse(await readFile(new URL('../frontend/entries.json', import.meta.url), 'utf8'));
export const frontendBanner = '/* Generated: npm run build:frontend */\n';
export const browserTargets = ['chrome100', 'firefox110', 'safari16'];
const names = new Set(), outputs = new Set();
for (const entry of frontendEntries) {
  if (names.has(entry.name)) throw new Error(`Duplicate frontend entry: ${entry.name}`);
  names.add(entry.name);
  for (const output of entry.outputs) {
    if (outputs.has(output.path)) throw new Error(`Duplicate frontend output: ${output.path}`);
    outputs.add(output.path);
  }
}

// These are the four filenames selected by the Chunnel homepage template.
export async function compileHomeEntry(glass, consent) {
  const entry = consent ? 'home-consent-controller' : 'home-controller';
  const { code } = await compileFrontendEntry(entry, { minify: false, define: {
    __CHUNNEL_HOME_GLASS__: String(glass), __CHUNNEL_HOME_CONSENT__: String(consent),
  } });
  return { filename: `chunnel-home${glass ? '-glass' : ''}${consent ? '-consent' : ''}.js`, code };
}

export async function compileFrontendEntry(name, { minify = true, define } = {}) {
  const entry = frontendEntries.find(item => item.name === name);
  if (!entry) throw new Error(`Unknown frontend entry: ${name}`);
  // Immediate editor bundles and the shared feedback bridge benefit from
  // whole-program compression after module deduplication. Keep public properties.
  const compressEntry = minify && ['document-editor', 'editor-page', 'feedback-loader', 'cookie-consent', 'home-session', 'home-account', 'home-preferences', 'home-feed', 'mobile-nav', 'shell-glass'].includes(name);
  // Wrap the entire side-effect graph. A late duplicate must not create new
  // session owners, listeners or dialogs after the first successful handoff.
  const guard = name === 'home-features' ? {
    banner: { js: 'if (!window.ChunnelHomeFeaturesReady) { window.ChunnelHome?.stop();' },
    footer: { js: 'window.ChunnelHomeFeaturesReady = true; }' },
  } : name === 'editor-emoji-picker' ? {
    banner: { js: 'if (!window.ChunnelEmoji) {' }, footer: { js: '}' },
  } : {};
  const result = await build({
    absWorkingDir: frontendRoot,
    entryPoints: [resolve(frontendRoot, entry.source)],
    bundle: true, write: false, format: 'iife', platform: 'browser',
    target: browserTargets, minify: minify && !compressEntry, legalComments: 'none', charset: 'utf8',
    tsconfig: resolve(frontendRoot, 'tsconfig.frontend.json'),
    define: { 'process.env.NODE_ENV': '"production"', ...define },
    ...guard,
    metafile: true,
  });
  if (result.outputFiles.length !== 1) throw new Error(`${name}: register CSS or additional outputs explicitly`);
  let code = result.outputFiles[0].text;
  if (minify && ['home-account', 'home-preferences', 'home-feed', 'mobile-nav', 'shell-glass'].includes(name)) {
    code = await minifyHomeJavaScript(code);
  } else if (compressEntry) {
    const compressed = await compressJavaScript(code, {
      ecma: 2022, compress: { passes: name === 'feedback-loader' ? 2 : 3 }, mangle: true,
      format: { comments: false, ascii_only: false },
    });
    if (!compressed.code) throw new Error(`${name}: compression produced no code`);
    code = compressed.code + '\n';
  }
  return { code, inputs: Object.keys(result.metafile.inputs) };
}
