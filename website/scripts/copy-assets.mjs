// copy-assets copies the repository files that the site serves into public/
// before the build. The repository keeps one copy of each file. Thus the
// site cannot drift from the README demo, the console icon, or the console
// fonts. public/ is not in git.
import { copyFileSync, mkdirSync, rmSync } from "node:fs";
import path from "node:path";

import { repoRoot } from "./release-facts.mjs";

const publicDir = path.join(repoRoot, "website", "public");

// The published path under public/, then the repository source.
export const ASSETS = [
  ["demo/first-use.gif", "docs/assets/first-use-v1.3.0/first-use.gif"],
  ["demo/poster.png", "docs/assets/first-use-v1.3.0/poster.png"],
  // The splash plays the Console tour from these files. The GIF, the title
  // preview, the capture record, and the transcript stay in the repository,
  // and the splash links to the transcript there.
  ...["console.mp4", "console.webm", "poster.png"].map((file) => [
    `demo/console/${file}`, `docs/assets/console-demo/${file}`,
  ]),
  ["favicon.svg", "console/src/favicon.svg"],
  // The RFC 9116 security contact.
  [".well-known/security.txt", "website/well-known/security.txt"],
  // Cloudflare static asset headers (HSTS).
  ["_headers", "website/_headers"],
  // The splash page uses the console fonts and ships their license.
  ...[
    "Geist-Regular.woff2",
    "Geist-Medium.woff2",
    "Geist-SemiBold.woff2",
    "GeistMono-Regular.woff2",
    "GeistMono-Medium.woff2",
    "GeistMono-SemiBold.woff2",
    "LICENSE.txt",
  ].map((file) => [`fonts/${file}`, `console/src/fonts/${file}`]),
];

// public/ holds only these copies, so the script clears it first. A file
// that leaves the list then leaves the site too.
rmSync(publicDir, { recursive: true, force: true });
for (const [published, source] of ASSETS) {
  const target = path.join(publicDir, published);
  mkdirSync(path.dirname(target), { recursive: true });
  copyFileSync(path.join(repoRoot, source), target);
}
console.log(`assets: copied ${ASSETS.length} files into public/`);
