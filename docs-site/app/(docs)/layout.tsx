import type { ReactNode } from 'react';
import Image from 'next/image';
import { DocsLayout } from 'fumadocs-ui/layouts/docs';
import { source } from '../../lib/source';
import icon from '../../public/img/vigara-icon.png';

export default function DocumentationLayout({ children }: { children: ReactNode }) {
  return (
    <DocsLayout
      tree={source.getPageTree()}
      nav={{
        title: (
          <>
            <Image src={icon} alt="" width={28} height={28} priority />
            Vigara
          </>
        ),
      }}
      githubUrl="https://github.com/deranjer/vigara"
    >
      {children}
    </DocsLayout>
  );
}
