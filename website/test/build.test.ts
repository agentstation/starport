import { execFileSync } from 'node:child_process';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { gzipSync } from 'node:zlib';
import { beforeAll, describe, expect, it } from 'vitest';

import { contentRevision, listFiles, repoRoot, siteDir } from '../scripts/release-facts.mjs';
import { AREAS, docsUrl } from '../src/lib/docs-routes';
import { DocsSearch, SEARCH_INDEX_URL, SEARCH_OPTIONS, type SearchIndex, type SearchPage, type SearchText, searchTextUrl } from '../src/lib/docs-search';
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

  // The root layout loads the brand faces (fonts.css) on every route. A page
  // sheet that declares the same face again only adds bytes.
  it('declares each font face once in the stylesheets of each page', () => {
    for (const file of ['index.html', 'docs.html', '404.html']) {
      const html = readFileSync(path.join(outDir, file), 'utf8');
      const sheets = [...new Set([...html.matchAll(/<link[^>]+href="\/([^"]+\.css)"/g)].map(([, href]) => href))];
      const css = sheets.map((href) => readFileSync(path.join(outDir, href), 'utf8')).join('\n');
      const faces = [...css.matchAll(/@font-face\s*\{([^}]*)\}/g)].map(([, body]) =>
        ['font-family', 'font-style', 'font-weight'].map((name) => body.match(new RegExp(`${name}:\\s*([^;]+)`))?.[1].trim()).join(' '),
      );
      expect(faces.length, file).toBeGreaterThan(0);
      expect(faces.filter((face, index) => faces.indexOf(face) !== index), file).toEqual([]);
    }
  });

  // The splash page has no search button, but the search hot key opens the
  // docs search there as on the docs pages. The dialog is in the page
  // scripts, and nothing on the page loads the index before the dialog opens.
  it('mounts the search dialog on the splash page and leaves the index unloaded', () => {
    const html = readFileSync(path.join(outDir, 'index.html'), 'utf8');
    // The page payload names the SiteSearch client component once, and the
    // splash content is a child of that element. The 404 boundary in the
    // same payload also uses SiteSearch, so the reference alone proves
    // nothing.
    const reference = html.match(/(?:\\n|")([0-9a-f]+):I\[\d+,\[[^\]]*\],\\"SiteSearch\\"\]/);
    expect(reference, 'SiteSearch client reference').not.toBeNull();
    expect(html).toContain(`[\\"$\\",\\"$L${reference![1]}\\",null,{\\"children\\":[\\"$\\",\\"div\\",null,{\\"className\\":\\"splash\\"`);
    const scripts = [...html.matchAll(/<script[^>]+src="\/([^"]+)"/g)].map(([, src]) => src);
    const code = scripts.map((src) => readFileSync(path.join(outDir, src), 'utf8'));
    expect(code.some((script) => script.includes('Search the docs'))).toBe(true);
    expect(html).not.toContain(SEARCH_INDEX_URL);
    expect(html).not.toMatch(/data-search/);
  });

  it('writes one page for each docs/site page', () => {
    const urls = pageUrls();
    expect(urls.length).toBeGreaterThan(40);
    expect(urls).toContain('/docs/configure/settings');
    const missing = urls.filter((url) => !existsSync(outputFile(url)));
    expect(missing).toEqual([]);
  });

  it('writes the search index without the page text, and one text file for each page', () => {
    const index: SearchIndex = JSON.parse(readFileSync(path.join(outDir, 'docs', 'search.json'), 'utf8'));
    expect(index.version).toBe(1);
    expect(index.pages.map((page) => page.url).sort()).toEqual(pageUrls().sort());
    const texts = readdirSync(path.join(outDir, 'docs', 'search-text')).sort();
    expect(texts).toEqual([...new Set(index.pages.map((page) => `${page.text}.json`))].sort());
    // The first query reads the index alone, so the index stays small: it
    // holds no paragraph text, only the titles, headings, and term lists.
    const body = readFileSync(path.join(outDir, 'docs', 'search.json'), 'utf8');
    expect(gzipSync(body).length).toBeLessThan(120_000);
    for (const page of index.pages) {
      const text: SearchText = JSON.parse(readFileSync(path.join(outDir, searchTextUrl(page.text).slice(1)), 'utf8'));
      expect(text.length, page.url).toBe(page.paragraphs.length);
      const copied = text.filter((paragraph) => paragraph.length > 60 && body.includes(JSON.stringify(paragraph).slice(1, -1)));
      expect(copied, page.url).toEqual([]);
    }
  });

  // The dialog ranks as the Fumadocs search ranks. The test makes the
  // Fumadocs search database from the same records, with the build's
  // options, and both give the same results in the same order.
  it('finds the same results in the same order as the Fumadocs search', async () => {
    const index: SearchIndex = JSON.parse(readFileSync(path.join(outDir, 'docs', 'search.json'), 'utf8'));
    const text = (page: SearchPage): SearchText =>
      JSON.parse(readFileSync(path.join(outDir, searchTextUrl(page.text).slice(1)), 'utf8'));
    const engine = new DocsSearch(index);
    const { initAdvancedSearch } = await import('fumadocs-core/search/server');
    const database = initAdvancedSearch({
      ...SEARCH_OPTIONS,
      indexes: index.pages.map((page) => {
        const paragraphs = text(page);
        // A lead paragraph on a page with headings is the description. On a
        // page without headings, all paragraphs are contents, in order.
        const lead = page.lead === 1 && page.headings.length > 0 ? 1 : 0;
        return {
          id: page.url,
          url: page.url,
          title: page.title,
          breadcrumbs: page.breadcrumbs,
          description: lead ? paragraphs[0] : undefined,
          structuredData: {
            headings: page.headings.map(([id, content]) => ({ id, content })),
            contents: page.paragraphs.slice(lead).map(([heading], i) => ({
              heading: heading || undefined,
              content: paragraphs[lead + i],
            })),
          },
        };
      }),
    });
    const results = (query: string) =>
      engine.search(query).map((result) => ({
        id: result.id,
        type: result.type,
        url: result.url,
        content: result.type === 'text' ? text(index.pages[result.page])[result.paragraph] : result.title,
      }));
    for (const query of ['routing', 'budget', 'backup', 'SCIM', 'rout', 'b', 'rate limit budget', 'openai-compatible', "it's", 'v1', 'zzzz']) {
      const expected = (await database.search(query)).map(({ id, type, url, content }) => ({ id, type, url, content }));
      expect(results(query), query).toEqual(expected);
    }
    const pages = (query: string) => engine.search(query).filter((result) => result.type === 'page').slice(0, 3).map((result) => result.url);
    expect(pages('routing')[0]).toBe('/docs/api-compatibility/routing-and-presets');
    expect(pages('backup')[0]).toBe('/docs/storage/backup-and-restore');
    expect(pages('SCIM')[0]).toBe('/docs/operate-starport/identity');
    for (const page of engine.search('routing').filter((result) => result.type === 'page')) {
      expect(page.breadcrumbs.length).toBeGreaterThan(0);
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
    expect(Object.keys(manifest.files).filter((file) => file.startsWith('docs/search-text/')).length).toBeGreaterThan(40);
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

  // The layout added a "Documentation" link above the page tree, whose root
  // page has the same name, so the sidebar showed it twice and marked both.
  it('gives every docs page one sidebar link to the docs home and one active item', () => {
    for (const file of pageUrls().map(outputFile)) {
      const html = readFileSync(file, 'utf8');
      expect(html.match(/<a[^>]*>Documentation<\/a>/g) ?? [], file).toHaveLength(1);
      expect(html.match(/data-active="true"/g) ?? [], file).toHaveLength(1);
    }
  });

  it('gives every docs page and the 404 page a footer with the source, releases, and license links', () => {
    for (const file of pageUrls().map(outputFile).concat(path.join(outDir, '404.html'))) {
      const footer = readFileSync(file, 'utf8').match(/<footer[\s>][\s\S]*?<\/footer>/)?.[0] ?? '';
      expect(footer, file).toContain('href="https://github.com/agentstation/starport"');
      expect(footer, file).toContain('href="https://github.com/agentstation/starport/releases"');
      expect(footer, file).toContain('href="https://github.com/agentstation/starport/blob/main/LICENSE"');
    }
  });

  // The GitHub icon of the layout was an svg role="img" with no name (axe
  // svg-img-alt), and the home layout header of the 404 page put links and
  // blocks directly in a list (axe list).
  it('gives no docs page or 404 page an unnamed image svg or the home layout header', () => {
    for (const file of pageUrls().map(outputFile).concat(path.join(outDir, '404.html'))) {
      const html = readFileSync(file, 'utf8');
      const unnamed = (html.match(/<svg[^>]*role="img"[^>]*>/g) ?? []).filter((svg) => !/aria-label=|aria-labelledby=/.test(svg));
      expect(unnamed, file).toEqual([]);
      expect(html, file).not.toContain('id="nd-nav"');
    }
  });

  // A Markdown table renders its header row as th cells with no scope, so
  // a screen reader cannot tie a body cell to its column (axe
  // scope-attr-valid, WCAG 1.3.1). The docs home has a table, so the case
  // cannot pass on a site without header cells.
  it('gives every header cell of every docs table a column scope', () => {
    const headers = (html: string) => html.match(/<th(?=[\s>])[^>]*>/g) ?? [];
    expect(headers(readFileSync(outputFile('/docs'), 'utf8')).length).toBeGreaterThan(0);
    for (const file of pageUrls().map(outputFile)) {
      const unscoped = headers(readFileSync(file, 'utf8')).filter((th) => !/\sscope="col"/.test(th));
      expect(unscoped, file).toEqual([]);
    }
  });

  it('gives the 404 page a search control and a link to each documentation section', () => {
    const html = readFileSync(path.join(outDir, '404.html'), 'utf8');
    expect(html).toContain('data-search-full');
    expect(html).toContain('href="/docs"');
    for (const area of AREAS) expect(html).toContain(`href="/docs/${area.slug}"`);
    expect(AREAS.length).toBeGreaterThanOrEqual(4);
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
