import postcss from 'postcss';
import cssnano from 'cssnano';
import { browserTargets } from './frontend_entries.mjs';

// Preserve authored color precision and transform interpolation. Only the
// homepage's complete, already partitioned sheet receives this final pass.
export const homeCSSCompressionOptions = {
  overrideBrowserslist: browserTargets.map(target => target.replace(/(\d)/, ' $1')),
  colormin: false,
  reduceTransforms: false,
  calc: false,
  minifyGradients: false,
  normalizeTimingFunctions: false,
  convertValues: false,
  discardComments: { removeAll: true },
};

export async function minifyHomeCSS(css, filename) {
  const result = await postcss([cssnano({ preset: ['default', homeCSSCompressionOptions] })]).process(css, { from: filename });
  const warnings = result.warnings();
  if (warnings.length) throw new Error(warnings.map(warning => warning.toString()).join('\n'));
  return result.css;
}
