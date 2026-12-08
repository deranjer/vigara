import { posix } from 'node:path';
import type { ComponentProps } from 'react';
import type { Metadata } from 'next';
import { notFound } from 'next/navigation';
import { DocsBody, DocsPage, DocsTitle } from 'fumadocs-ui/page';
import defaultMdxComponents, { createRelativeLink } from 'fumadocs-ui/mdx';
import { source } from '../../../lib/source';
import { basePath } from '../../../site.mjs';

type PageProps = {
  params: Promise<{ slug?: string[] }>;
};

export const dynamicParams = false;

export function generateStaticParams() {
  return source.generateParams();
}

export async function generateMetadata({ params }: PageProps): Promise<Metadata> {
  const page = source.getPage((await params).slug);
  if (!page) notFound();

  return {
    title: page.data.title,
    description: page.data.description,
    alternates: { canonical: `${basePath}${page.url}${page.url.endsWith('/') ? '' : '/'}` },
  };
}

export default async function DocumentationPage({ params }: PageProps) {
  const page = source.getPage((await params).slug);
  if (!page) notFound();

  const Content = page.data.body;
  const RelativeLink = createRelativeLink(source, page);
  const sourcePath = page.path;
  const sourceDirectory = posix.dirname(sourcePath);

  function MarkdownLink({ href, ...props }: ComponentProps<'a'>) {
    if (!href || /^(?:[a-z][a-z\d+.-]*:|[/#])/i.test(href)) {
      return <RelativeLink href={href} {...props} />;
    }

    if (href.endsWith('.json')) {
      const asset = posix.resolve('/', sourceDirectory, href);
      return <a href={basePath + asset} {...props} />;
    }

    const relativeHref = href.startsWith('.') ? href : `./${href}`;
    if (/\.mdx?(?:[?#]|$)/.test(relativeHref) && !source.getPageByHref(relativeHref, { dir: sourceDirectory })) {
      throw new Error(`Broken documentation link in ${sourcePath}: ${href}`);
    }
    return <RelativeLink href={relativeHref} {...props} />;
  }

  return (
    <DocsPage toc={page.data.toc}>
      <DocsTitle>{page.data.title}</DocsTitle>
      <DocsBody>
        <Content components={{ ...defaultMdxComponents, a: MarkdownLink }} />
      </DocsBody>
    </DocsPage>
  );
}
