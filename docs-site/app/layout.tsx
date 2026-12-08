import type { Metadata } from 'next';
import type { ReactNode } from 'react';
import { RootProvider } from 'fumadocs-ui/provider/next';
import { basePath } from '../site.mjs';
import './global.css';

export const metadata: Metadata = {
  metadataBase: new URL('https://deranjer.github.io'),
  title: {
    default: 'Vigara Documentation',
    template: '%s | Vigara',
  },
  description: 'Install Vigara and manage devices, Compose stacks, monitoring, and backups.',
  icons: { icon: `${basePath}/img/vigara-icon.png` },
};

export default function RootLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="en" suppressHydrationWarning>
      <body className="flex min-h-screen flex-col">
        <RootProvider search={{ options: { type: 'static', api: `${basePath}/search-index.json` } }}>
          {children}
        </RootProvider>
      </body>
    </html>
  );
}
