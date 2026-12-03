// Compile only the opt-in homepage style, without touching shared bundles.
import { readFile, writeFile } from 'node:fs/promises';
import { transform } from 'esbuild';
const source = new URL('../themes/chunnel/assets/css/home-renewed.source.css', import.meta.url);
const output = new URL('../themes/chunnel/assets/css/home-renewed.css', import.meta.url);
const result = await transform(await readFile(source, 'utf8'), {
  loader: 'css', minify: true, target: ['chrome100', 'firefox110', 'safari16'],
  legalComments: 'none', charset: 'utf8',
});
const compiled = '/* Generated: npm run build:theme */\n' + result.code;
if (process.argv.includes('--check')) {
  if (await readFile(output, 'utf8').catch(() => '') !== compiled) throw new Error('home-renewed.css is stale');
} else {
  await writeFile(output, compiled);
}
console.log(`home-renewed.css ${process.argv.includes('--check') ? 'verified' : 'built'}`);
