// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";

import { RolldownMagicString } from "rolldown";
import type { Plugin } from "vite";

import { files } from "./declarations.js";

// esbuild and webpack keep every member of a namespace that a named import reaches
// through a barrel, so built code imports each namespace from its own file.
const PACKAGES = ["@synnaxlabs/x"];
const DIST_EXPORT = "./dist/*";

const NAMED = /\b(import|export)\s*\{([^}]*)\}\s*from\s*(["'])([^"']+)\3;?/g;
const STAR_AS = /export\s*\*\s*as\s+([\w$]+)\s+from\s*(["'])(\.{1,2}\/[^"']+)\2/g;
const STAR = /export\s*\*\s*from\s*(["'])(\.{1,2}\/[^"']+)\1/g;

/** The file of each namespace that a module exports, by namespace name. */
type Namespaces = Map<string, string>;

interface Edit {
  start: number;
  end: number;
  content: string;
}

const namespacesOf = (file: string, cache: Map<string, Namespaces>): Namespaces => {
  const cached = cache.get(file);
  if (cached != null) return cached;
  const found: Namespaces = new Map();
  cache.set(file, found);
  if (!existsSync(file)) return found;
  const code = readFileSync(file, "utf8");
  const dir = path.dirname(file);
  for (const [, name, , spec] of code.matchAll(STAR_AS))
    found.set(name, path.resolve(dir, spec));
  for (const [, , spec] of code.matchAll(STAR))
    for (const [name, target] of namespacesOf(path.resolve(dir, spec), cache))
      if (!found.has(name)) found.set(name, target);
  return found;
};

const relative = (from: string, to: string): string => {
  const rel = path.relative(from, to).split(path.sep).join("/");
  return rel.startsWith(".") ? rel : `./${rel}`;
};

/**
 * @returns a function that gives the specifier of each namespace a module exports, by
 * namespace name, for a specifier imported by a file in `dir`. It resolves the bare
 * specifiers in PACKAGES from `root`, and relative specifiers against `dir` when
 * `relatives` is set.
 */
const createLookup = (root: string, relatives: boolean) => {
  const cache = new Map<string, Namespaces>();
  const require = createRequire(path.join(root, "package.json"));
  const packages = new Map<string, Map<string, string>>();
  const fromPackage = (name: string): Map<string, string> => {
    const cached = packages.get(name);
    if (cached != null) return cached;
    let specs = new Map<string, string>();
    let entry: string | null = null;
    try {
      entry = require.resolve(name);
    } catch {
      // A package that does not depend on this one has nothing to rewrite.
    }
    if (entry != null) {
      let pkgDir = path.dirname(entry);
      while (!existsSync(path.join(pkgDir, "package.json")))
        pkgDir = path.dirname(pkgDir);
      const manifest = JSON.parse(
        readFileSync(path.join(pkgDir, "package.json"), "utf8"),
      );
      if (manifest.exports?.[DIST_EXPORT] !== DIST_EXPORT)
        throw new Error(`${name} must export "${DIST_EXPORT}" for its namespaces`);
      specs = new Map(
        Array.from(namespacesOf(entry, cache), ([ns, file]) => {
          const rel = path.relative(pkgDir, file).split(path.sep).join("/");
          if (!rel.startsWith("dist/"))
            throw new Error(`${name}: namespace ${ns} is outside dist: ${rel}`);
          return [ns, `${name}/${rel}`];
        }),
      );
    }
    packages.set(name, specs);
    return specs;
  };
  return (spec: string, dir: string): Map<string, string> | undefined => {
    if (PACKAGES.includes(spec)) return fromPackage(spec);
    if (!relatives || !spec.startsWith(".")) return undefined;
    const ns = namespacesOf(path.resolve(dir, spec), cache);
    return new Map(Array.from(ns, ([name, file]) => [name, relative(dir, file)]));
  };
};

type Lookup = ReturnType<typeof createLookup>;

const editsOf = (code: string, dir: string, lookup: Lookup): Edit[] => {
  const edits: Edit[] = [];
  for (const match of code.matchAll(NAMED)) {
    const [statement, kind, names, quote, spec] = match;
    const specs = lookup(spec, dir);
    if (specs == null || specs.size === 0) continue;
    const kept: string[] = [];
    const stars: string[] = [];
    for (const raw of names.split(",")) {
      const name = raw.trim();
      if (name === "") continue;
      const [imported, local = imported] = name.split(/\s+as\s+/);
      const target = specs.get(imported);
      if (target == null || name.startsWith("type ")) kept.push(name);
      else stars.push(`${kind} * as ${local} from ${quote}${target}${quote};`);
    }
    if (stars.length === 0) continue;
    if (kept.length > 0)
      stars.unshift(`${kind} { ${kept.join(", ")} } from ${quote}${spec}${quote};`);
    // The statements share one line, so the emitted source maps still line up.
    edits.push({
      start: match.index,
      end: match.index + statement.length,
      content: stars.join(" "),
    });
  }
  return edits;
};

/**
 * Rewrites each named import or re-export of a namespace in the JavaScript files under
 * `outDir` to a namespace import of the file that holds it. Namespaces come from
 * relative imports and from the packages in PACKAGES, resolved from `root`.
 */
export const rewriteNamespaces = (outDir: string, root: string): void => {
  const lookup = createLookup(root, true);
  for (const file of files(outDir, (name) => name.endsWith(".js"))) {
    const code = readFileSync(file, "utf8");
    const edits = editsOf(code, path.dirname(file), lookup);
    if (edits.length === 0) continue;
    let rewritten = "";
    let last = 0;
    for (const { start, end, content } of edits) {
      rewritten += code.slice(last, start) + content;
      last = end;
    }
    writeFileSync(file, rewritten + code.slice(last));
  }
};

/**
 * Rewrites each named import or re-export of a namespace from the packages in PACKAGES
 * in a bundled build's chunks, as {@link rewriteNamespaces} does.
 */
export const namespaceImports = (): Plugin => {
  let root = "";
  let lookup: Lookup | null = null;
  return {
    name: "vite-plugin-namespace-imports",
    apply: "build",
    configResolved: (config) => {
      root = config.root;
      lookup = null;
    },
    renderChunk: (code) => {
      lookup ??= createLookup(root, false);
      const edits = editsOf(code, root, lookup);
      if (edits.length === 0) return null;
      const s = new RolldownMagicString(code);
      for (const { start, end, content } of edits) s.overwrite(start, end, content);
      return s;
    },
  };
};
