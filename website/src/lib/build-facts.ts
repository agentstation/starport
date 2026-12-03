import { contentRevision, listFiles, release, siteDir, starmapVersion } from '../../scripts/release-facts.mjs';

// The facts that identify this documentation build: the same three facts
// that the in-binary renderer prints in its page header
// (console/src/docs/site.tsx). docs/site/index.md tells the reader to compare
// them with the installed gateway. The manifest records the same values.
export type BuildFacts = { release: string; starmap: string; contentRevision: string };

let facts: BuildFacts | undefined;

// buildFacts reads the facts once per build process. The content revision
// hashes the whole docs/site tree, so every page shares one result.
export function buildFacts(): BuildFacts {
  facts ??= { release: release(), starmap: starmapVersion(), contentRevision: contentRevision(listFiles(siteDir)) };
  return facts;
}

// shortRevision is the revision that the page header prints, as in the
// console. The title attribute keeps the full digest.
export function shortRevision(revision: string): string {
  return revision.slice(0, 12);
}
