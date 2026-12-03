import { initSearch } from '../../shared/search-controller';
import type {} from './home-types';

// Download alongside the stylesheet. Only its owner may mount the preview.
window.ChunnelHomeSearch ??= initSearch;
