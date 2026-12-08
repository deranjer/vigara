import { fileURLToPath } from 'node:url';
import { createMDX } from 'fumadocs-mdx/next';
import { basePath } from './site.mjs';

const withMDX = createMDX();

export default withMDX({
  basePath,
  output: 'export',
  trailingSlash: true,
  images: { unoptimized: true },
  turbopack: { root: fileURLToPath(new URL('..', import.meta.url)) },
});
