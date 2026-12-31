import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import mermaid from 'astro-mermaid';

const site = process.env.SITE_URL || 'https://mitchell-abbott.github.io';
const base = process.env.SITE_BASE ?? '/maldrek';

export default defineConfig({
  site,
  base: base === '/' ? '' : base,
  integrations: [
    mermaid({
      autoTheme: true,
      enableLog: false,
    }),
    starlight({
      title: 'Maldrek',
      description:
        'Branch-first discipline, tailored SDLC specialists, and frozen review sweeps for AI coding agents across 19 harnesses.',
      logo: {
        src: './src/assets/logo.svg',
        alt: 'Maldrek logo',
      },
      favicon: '/favicon.svg',
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/mitchell-abbott/maldrek',
        },
      ],
      editLink: {
        baseUrl: 'https://github.com/mitchell-abbott/maldrek/edit/release/next/site/',
      },
      customCss: ['./src/styles/custom.css'],
      sidebar: [
        {
          label: 'Getting Started',
          items: [
            { slug: 'getting-started/quickstart' },
            { slug: 'getting-started/modes-and-profiles' },
            { slug: 'getting-started/ai-prompts' },
          ],
        },
        {
          label: 'Guides',
          items: [
            { slug: 'guides/workflow-lifecycle' },
            { slug: 'guides/quality-bar-and-sweeps' },
            { slug: 'guides/specialists-and-swarms' },
            { slug: 'guides/simplification' },
            { slug: 'guides/hooks-and-compaction' },
            { slug: 'guides/teams-and-ci' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { slug: 'reference/configuration' },
            { slug: 'reference/cli' },
            { slug: 'reference/harnesses' },
            { slug: 'reference/blueprints' },
            { slug: 'reference/languages' },
          ],
        },
      ],
    }),
  ],
});
