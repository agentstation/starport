import { execFileSync } from 'node:child_process';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { beforeAll, describe, expect, it, vi } from 'vitest';

import { contentRevision, listFiles, repoRoot, siteDir } from '../scripts/release-facts.mjs';
import { docsUrl } from '../src/lib/docs-routes';
import { SOCIAL_CARD } from '../src/lib/social-card';

const websiteDir = path.join(repoRoot, 'website');
const outDir = path.join(websiteDir, 'out');
const siteUrl = 'https://starport.agentstation.ai';

// outputFile is the exported HTML file of a site URL. With trailingSlash
// false, Next writes /docs as docs.html and /docs/start as docs/start.html.
function outputFile(url: string): string {
  return path.join(outDir, `${url === '/' ? 'index' : url.slice(1)}.html`);
}

function pageUrls(): string[] {
  return listFiles(siteDir)
    .filter((file) => file.endsWith('.md'))
    .map((file) => docsUrl(file.slice('docs/site/'.length)));
}

function htmlFiles(dir: string): string[] {
  return readdirSync(dir, { recursive: true, encoding: 'utf8' })
    .filter((file) => file.endsWith('.html'))
    .map((file) => path.join(dir, file));
}

// The build runs once for the whole file, in the same steps as `pnpm build`.
beforeAll(() => {
  const run = (...args: string[]) => execFileSync(process.execPath, args, { cwd: websiteDir, stdio: 'inherit' });
  run('scripts/copy-assets.mjs');
  run(path.join('node_modules', 'next', 'dist', 'bin', 'next'), 'build');
  run('scripts/build-manifest.mjs');
});

describe('site build', () => {
  it('exports the exact Console media referenced by the splash and no other demo file', () => {
    for (const file of ['console.mp4', 'console.webm', 'poster.png']) {
      const source = readFileSync(path.join(repoRoot, 'docs/assets/console-demo', file));
      const exported = readFileSync(path.join(outDir, 'demo/console', file));
      expect(exported.equals(source), file).toBe(true);
    }
    expect(readdirSync(path.join(outDir, 'demo/console')).sort()).toEqual(['console.mp4', 'console.webm', 'poster.png']);
  });

  it('exports the exact security contact at the RFC 9116 path', () => {
    const source = readFileSync(path.join(websiteDir, 'well-known', 'security.txt'));
    const exported = readFileSync(path.join(outDir, '.well-known', 'security.txt'));
    expect(exported.equals(source)).toBe(true);
    expect(source.toString('utf8')).toContain('Contact: mailto:security@agentstation.ai\n');
  });

  it('writes the splash page, the docs home, the start page, and the 404 page', () => {
    for (const file of ['index.html', 'docs.html', 'docs/start.html', '404.html']) {
      expect(existsSync(path.join(outDir, file)), file).toBe(true);
    }
    expect(readFileSync(path.join(outDir, 'index.html'), 'utf8')).toContain('<html lang="en"');
  });

  it('writes one page for each docs/site page', () => {
    const urls = pageUrls();
    expect(urls.length).toBeGreaterThan(40);
    expect(urls).toContain('/docs/configure/settings');
    const missing = urls.filter((url) => !existsSync(outputFile(url)));
    expect(missing).toEqual([]);
  });

  it('writes the static search index', () => {
    const index = JSON.parse(readFileSync(path.join(outDir, 'docs', 'search.json'), 'utf8'));
    expect(index).toBeTypeOf('object');
    expect(JSON.stringify(index)).toContain('/docs/start');
  });

  // The index indexes the two fields the dialog searches and groups by, and
  // the dialog's own client still finds pages and their sections in it, with
  // the url, type, and page breadcrumbs it reads from the stored documents.
  it('indexes the content and the page alone, and the dialog search still finds pages and sections', async () => {
    const body = readFileSync(path.join(outDir, 'docs', 'search.json'), 'utf8');
    expect(JSON.parse(body).index.searchablePropertiesWithTypes).toEqual({ content: 'string', page_id: 'string' });
    const { staticClient } = await import('fumadocs-core/search/client/orama-static');
    vi.stubGlobal('fetch', async () => new Response(body));
    try {
      const results = await staticClient({ from: '/docs/search.json' }).search('routing');
      const pages = results.filter((result) => result.type === 'page');
      const sections = results.filter((result) => result.type !== 'page');
      expect(pages.length).toBeGreaterThan(0);
      expect(sections.length).toBeGreaterThan(0);
      for (const result of results) expect(result.url).toMatch(/^\/docs\//);
      for (const page of pages) expect(page.breadcrumbs?.length).toBeGreaterThan(0);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('writes the manifest with the console content revision', () => {
    const manifest = JSON.parse(readFileSync(path.join(outDir, 'docs', 'manifest.json'), 'utf8'));
    expect(Object.keys(manifest)).toEqual([
      'starport_release',
      'starmap_module_version',
      'content_revision',
      'generated_at',
      'files',
    ]);
    expect(manifest.content_revision).toBe(contentRevision(listFiles(siteDir)));
    expect(manifest.files['index.html']).toMatch(/^[0-9a-f]{64}$/);
    expect(manifest.files['docs/search.json']).toMatch(/^[0-9a-f]{64}$/);
    expect(manifest.files['docs/manifest.json']).toBeUndefined();
  });

  it('writes a sitemap of the splash page and each docs page, and robots.txt names it', () => {
    const sitemap = readFileSync(path.join(outDir, 'sitemap.xml'), 'utf8');
    const locs = [...sitemap.matchAll(/<loc>([^<]+)<\/loc>/g)].map(([, loc]) => loc).sort();
    const expected = ['/', ...pageUrls()].map((url) => new URL(url, siteUrl).href).sort();
    expect(locs).toEqual(expected);
    expect(readFileSync(path.join(outDir, 'robots.txt'), 'utf8')).toContain(`Sitemap: ${siteUrl}/sitemap.xml`);
  });

  it('gives each page a title and a social card with its own title and URL', () => {
    const png = readFileSync(path.join(outDir, SOCIAL_CARD.url.slice(1)));
    expect([png.readUInt32BE(16), png.readUInt32BE(20)]).toEqual([SOCIAL_CARD.width, SOCIAL_CARD.height]);
    const image = `${siteUrl}${SOCIAL_CARD.url}`;
    for (const [url, title, ogUrl] of [
      ['/', 'Starport', siteUrl],
      ['/docs', 'Documentation · Starport', `${siteUrl}/docs`],
      ['/docs/start', 'Start · Starport', `${siteUrl}/docs/start`],
    ]) {
      const html = readFileSync(outputFile(url), 'utf8');
      expect(html, url).toContain(`<title>${title}</title>`);
      expect(html, url).toContain(`<meta property="og:title" content="${title}"/>`);
      expect(html, url).toContain(`<meta property="og:url" content="${ogUrl}"/>`);
      expect(html, url).toContain(`<meta property="og:image" content="${image}"/>`);
      expect(html, url).toContain('<meta name="twitter:card" content="summary_large_image"/>');
      expect(html, url).toContain(`<meta name="twitter:image" content="${image}"/>`);
    }
  });

  it('gives every page one h1', () => {
    const pages = ['/', ...pageUrls()].map(outputFile).concat(path.join(outDir, '404.html'));
    const wrong = pages.filter((file) => (readFileSync(file, 'utf8').match(/<h1[\s>]/g) ?? []).length !== 1);
    expect(wrong).toEqual([]);
  });

  it('gives every page one main landmark', () => {
    const pages = ['/', ...pageUrls()].map(outputFile).concat(path.join(outDir, '404.html'));
    const wrong = pages.filter((file) => (readFileSync(file, 'utf8').match(/<main[\s>]|role="main"/g) ?? []).length !== 1);
    expect(wrong).toEqual([]);
  });

  it('gives every docs page a main landmark, a skip link to it, and the build facts', () => {
    const manifest = JSON.parse(readFileSync(path.join(outDir, 'docs', 'manifest.json'), 'utf8'));
    for (const file of pageUrls().map(outputFile)) {
      const html = readFileSync(file, 'utf8');
      expect(html, file).toMatch(/<article[^>]*id="nd-page"[^>]*role="main"|<article[^>]*role="main"[^>]*id="nd-page"/);
      expect(html, file).toContain('href="#nd-page"');
      const fact = (key: string) => html.match(new RegExp(`data-fact="${key}"[^>]*>([^<]*)<`))?.[1];
      expect(fact('release'), file).toBe(manifest.starport_release);
      expect(fact('starmap'), file).toBe(manifest.starmap_module_version);
      expect(fact('content'), file).toBe(manifest.content_revision.slice(0, 12));
    }
  });

  it('leaves no Markdown link and resolves every documentation anchor', () => {
    const problems: string[] = [];
    for (const file of htmlFiles(path.join(outDir, 'docs')).concat(outputFile('/docs'))) {
      const html = readFileSync(file, 'utf8');
      for (const [, href] of html.matchAll(/href="([^"]+)"/g)) {
        if (!href) continue;
        if (/\.md(#|$)/.test(href) && !href.startsWith('https://github.com/')) problems.push(`${file}: ${href}`);
        const match = /^(\/docs[^#]*)?#(.+)$/.exec(href);
        if (!match) continue;
        const target = match[1] ? outputFile(match[1]) : file;
        if (!existsSync(target)) {
          problems.push(`${file}: ${href} names a missing page`);
          continue;
        }
        const id = decodeURIComponent(match[2] ?? '');
        if (!readFileSync(target, 'utf8').includes(`id="${id}"`)) problems.push(`${file}: ${href} names a missing anchor`);
      }
    }
    expect(problems).toEqual([]);
  });
});
