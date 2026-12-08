// Copies the repository's own Markdown (README, docs/*.md, CONTRIBUTING, CHANGELOG) into the site's
// content folder at build time, so the site never says something the repository doesn't. The copies
// are generated (git-ignored); edit the files in the repository, never under src/content/docs.
// Each page's first "# Heading" becomes its title; links to another synced file become site links,
// screenshots are served from public/assets, and links to any other repository file go to GitHub.
import { cpSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, normalize, posix } from "node:path";
import { fileURLToPath } from "node:url";

import { base } from "../site.config.mjs";

const site = dirname(dirname(fileURLToPath(import.meta.url)));
const repo = join(site, "..", "..");
const out = join(site, "src", "content", "docs");
const blob = "https://github.com/nduwork/pengupool-ai/blob/main/";

// Repository file → site slug. The sidebar order lives in astro.config.mjs.
export const pages = {
  "README.md": { slug: "overview", title: "What is PenguPool?" },
  "docs/install.md": { slug: "install" },
  "docs/getting-started.md": { slug: "getting-started" },
  "docs/guide.md": { slug: "guide" },
  "docs/harnesses.md": { slug: "harnesses" },
  "docs/cli.md": { slug: "cli" },
  "docs/websocket-api.md": { slug: "websocket-api" },
  "docs/design.md": { slug: "design", label: "Design" },
  "docs/troubleshooting.md": { slug: "troubleshooting" },
  "CONTRIBUTING.md": { slug: "contributing" },
  "CHANGELOG.md": { slug: "changelog" },
};

/** A link target in `from` (a repository path), rewritten for the site. */
export function rewrite(from, target) {
  if (/^([a-z]+:|#|\/)/i.test(target)) return target; // external, same-page or already absolute
  const [path, hash = ""] = target.split("#");
  const p = posix.normalize(posix.join(posix.dirname(from), path));
  const anchor = hash ? `#${hash}` : "";
  if (pages[p]) return `${base}/${pages[p].slug}/${anchor}`;
  if (p.startsWith("assets/")) return `${base}/${p}${anchor}`;
  return `${blob}${p}${anchor}`;
}

/** The page for repository file `from`: front matter, then the body with links rewritten. */
export function page(from, md) {
  if (from === "README.md") md = md.slice(md.indexOf("## At a glance")); // the centred logo and link row
  const h1 = md.match(/^# (.+)\n/m);
  const { title: t, label } = pages[from];
  const title = t ?? h1?.[1];
  if (!title) throw new Error(`${from}: no "# Title" line`);
  if (h1) md = md.replace(h1[0], "");
  md = md
    .replace(/\]\(([^)\s]+)\)/g, (_, t) => `](${rewrite(from, t)})`)
    .replace(/\b(src|srcset|href)="([^"]+)"/g, (_, a, t) => `${a}="${rewrite(from, t)}"`);
  const sidebar = label ? `sidebar:\n  label: ${JSON.stringify(label)}\n` : "";
  md = md.trimStart();
  // The changelog is long and names everything, so it would top most searches: it counts for less.
  if (from === "CHANGELOG.md") md = `<div data-pagefind-weight="0.2">\n\n${md}\n\n</div>\n`;
  return `---\ntitle: ${JSON.stringify(title)}\neditUrl: ${JSON.stringify(blob + from)}\n${sidebar}---\n${md}`;
}

if (normalize(process.argv[1] ?? "") === fileURLToPath(import.meta.url)) {
  for (const [from, { slug }] of Object.entries(pages)) {
    writeFileSync(join(out, `${slug}.md`), page(from, readFileSync(join(repo, from), "utf8")));
  }
  rmSync(join(site, "public", "assets"), { recursive: true, force: true });
  mkdirSync(join(site, "public", "assets"), { recursive: true });
  cpSync(join(repo, "assets", "screenshots"), join(site, "public", "assets", "screenshots"), { recursive: true });
  console.log(`synced ${Object.keys(pages).length} pages`);
}
