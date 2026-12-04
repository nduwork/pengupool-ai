// Fails the build when a link inside the built site (dist/) points at a page, file or #heading that
// isn't there. External links are not fetched.
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { base } from "../site.config.mjs";

const dist = join(dirname(dirname(fileURLToPath(import.meta.url))), "dist");
const html = (d) => readdirSync(d).flatMap((f) => (statSync(join(d, f)).isDirectory() ? html(join(d, f)) : f.endsWith(".html") ? [join(d, f)] : []));
const ids = new Map(); // file → its ids
const idsOf = (f) => ids.get(f) ?? ids.set(f, new Set([...readFileSync(f, "utf8").matchAll(/\sid="([^"]+)"/g)].map((m) => m[1]))).get(f);

const bad = [];
for (const file of html(dist)) {
  for (const [, url] of readFileSync(file, "utf8").matchAll(/\s(?:href|src)="([^"]+)"/g)) {
    if (/^([a-z]+:|\/\/)/i.test(url)) continue; // external
    const [path, hash] = url.replaceAll("&#38;", "&").split("#");
    if (path.startsWith("/") && !path.startsWith(`${base}/`)) {
      bad.push(`${file.slice(dist.length)}: ${url} (outside ${base}/)`);
      continue;
    }
    const p = decodeURIComponent(path);
    let target = p === "" ? file : p.startsWith("/") ? join(dist, p.slice(base.length)) : join(dirname(file), p);
    if (path.endsWith("/")) target = join(target, "index.html");
    if (!existsSync(target)) bad.push(`${file.slice(dist.length)}: ${url} (no such file)`);
    else if (hash && target.endsWith(".html") && !idsOf(target).has(decodeURIComponent(hash))) bad.push(`${file.slice(dist.length)}: ${url} (no #${hash})`);
  }
}
if (bad.length) {
  console.error(`broken links:\n  ${bad.join("\n  ")}`);
  process.exit(1);
}
console.log("links ok");
