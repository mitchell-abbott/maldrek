import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import mermaid from 'astro-mermaid';

const site = process.env.SITE_URL || 'https://maldrek.dev';
const base = process.env.SITE_BASE ?? '';
const normalizedBase = base === '/' ? '' : base.replace(/\/+$/, '');
const siteOrigin = new URL(site).origin;
const ogImageUrl = normalizedBase
  ? new URL(`/${normalizedBase.replace(/^\/+/, '')}/og-image.png`, siteOrigin).href
  : new URL('og-image.png', site.endsWith('/') ? site : `${site}/`).href;

const satteriExternalLinksPlugin = {
  name: 'maldrek-external-links',
  element: {
    filter: ['a'],
    visit(node, ctx) {
      const href = node.properties?.href;
      if (typeof href !== 'string' || (!href.startsWith('http://') && !href.startsWith('https://'))) {
        return;
      }
      try {
        if (new URL(href).origin === siteOrigin) return;
        ctx.setProperty(node, 'target', '_blank');
        const existing = Array.isArray(node.properties?.rel)
          ? node.properties.rel.flatMap((token) => String(token).split(/\s+/))
          : typeof node.properties?.rel === 'string'
            ? node.properties.rel.split(/\s+/)
            : [];
        const relSet = new Set(existing.filter(Boolean));
        relSet.add('noopener');
        relSet.add('noreferrer');
        ctx.setProperty(node, 'rel', [...relSet].join(' '));
      } catch {
        // Ignore malformed URLs and leave the link untouched.
      }
    },
  },
};

function externalLinksIntegration() {
  return {
    name: 'maldrek-external-links',
    hooks: {
      'astro:config:setup': async ({ config, updateConfig }) => {
        const processor = config.markdown?.processor;
        if (processor?.name !== 'satteri') return;
        const { satteri, isSatteriProcessor } = await import('@astrojs/markdown-satteri');
        if (!isSatteriProcessor(processor)) return;
        const existingOptions = processor.options || {};
        updateConfig({
          markdown: {
            processor: satteri({
              ...existingOptions,
              hastPlugins: [...(existingOptions.hastPlugins || []), satteriExternalLinksPlugin],
            }),
          },
        });
      },
    },
  };
}

export default defineConfig({
  site,
  base: normalizedBase,
  integrations: [
    externalLinksIntegration(),
    mermaid({
      autoTheme: true,
      enableLog: false,
      mermaidConfig: {
        flowchart: {
          useMaxWidth: true,
          htmlLabels: true,
          padding: 16,
          nodeSpacing: 36,
          rankSpacing: 44,
          curve: 'basis',
        },
        themeVariables: {
          fontSize: '15px',
        },
      },
    }),
    starlight({
      title: 'Maldrek',
      description:
        'Turn AI coding agents into a disciplined engineering team—with repo-tailored specialist skills, model & effort routing, independent pre-merge code reviews, and configurable guardrails.',
      head: [
        { tag: 'meta', attrs: { name: 'theme-color', content: '#0c1214' } },
        { tag: 'meta', attrs: { property: 'og:image', content: ogImageUrl } },
        { tag: 'meta', attrs: { property: 'og:image:type', content: 'image/png' } },
        { tag: 'meta', attrs: { property: 'og:image:width', content: '1200' } },
        { tag: 'meta', attrs: { property: 'og:image:height', content: '630' } },
        {
          tag: 'meta',
          attrs: {
            property: 'og:image:alt',
            content:
              'Maldrek — AI coding agents write code fast. Maldrek makes them ship like a real engineering team.',
          },
        },
        { tag: 'meta', attrs: { name: 'twitter:image', content: ogImageUrl } },
        {
          tag: 'meta',
          attrs: {
            name: 'twitter:image:alt',
            content:
              'Maldrek — AI coding agents write code fast. Maldrek makes them ship like a real engineering team.',
          },
        },
      ],
      components: {
        Header: './src/components/Header.astro',
        Footer: './src/components/Footer.astro',
        SocialIcons: './src/components/SocialIcons.astro',
        EditLink: './src/components/EditLink.astro',
      },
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
            { slug: 'guides/day-to-day-workflow' },
            { slug: 'guides/code-review-and-quality-bar' },
            { slug: 'guides/specialist-skills-and-teams' },
            { slug: 'guides/model-and-effort-routing' },
            { slug: 'guides/code-simplification' },
            { slug: 'guides/hooks-and-session-recovery' },
            { slug: 'guides/teams-and-ci' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { slug: 'reference/configuration' },
            { slug: 'reference/config-builder' },
            { slug: 'reference/cli' },
            { slug: 'reference/ai-coding-tools' },
            { slug: 'reference/skill-blueprints' },
            { slug: 'reference/languages' },
          ],
        },
      ],
    }),
  ],
});
