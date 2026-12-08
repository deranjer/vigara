import { loader } from 'fumadocs-core/source';
import { defineDocs } from 'fumadocs-mdx/macro';

const docs = defineDocs({
  dir: '../docs',
  docs: { async: false, postprocess: { includeProcessedMarkdown: false } },
  meta: { files: ['**/meta.json'] },
});

export const source = loader({
  baseUrl: '/',
  source: docs.toFumadocsSource(),
});
