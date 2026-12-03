import { minify } from '@swc/core';

// Inputs have already been lowered by esbuild to the shared browser targets.
// Keep the classic-script scope and public properties used between bundles.
export async function minifyHomeJavaScript(source) {
  const result = await minify(source, {
    ecma: 2022, module: false, compress: { passes: 5 }, mangle: true,
    format: { comments: false, ascii_only: false },
  });
  if (!result.code) throw new Error('Homepage compression produced no code');
  return result.code + '\n';
}
