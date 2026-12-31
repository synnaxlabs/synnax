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

import type { Plugin } from "vite";

import { files } from "./declarations.js";
import type { ExportEntry } from "./modules.js";

// esbuild and webpack keep every member of a namespace that a named import reaches
// through a barrel, so built code imports each namespace from its own subpath.
const PACKAGES = ["@synnaxlabs/x"];

const NAMED = /\b(import|export)\s*\{([^}]*)\}\s*from\s*(["'])([^"']+)\3;?/g;
const STAR_AS = /export\s*\*\s*as\s+([\w$]+)\s+from\s*(["'])([^"']+)\2/g;
const STAR = /export\s*\*\s*from\s*(["'])([^"']+)\1/g;
const SOURCE_EXTENSIONS = [".ts", ".tsx", "/index.ts", "/index.tsx"];

/** The file of each namespace that a module exports, by namespace name. */
type Namespaces = Map<string, string>;

/** Resolves a specifier imported by a file in `dir`, or gives null to skip it. */
type Resolve = (dir: string, spec: string) => string | null;

interface Edit {
  start: number;
  end: number;
  content: string;
}

const namespacesOf = (
  file: string,
  resolve: Resolve,
  cache: Map<string, Namespaces>,
): Namespaces => {
  const cached = cache.get(file);
  if (cached != null) return cached;
  const found: Namespaces = new Map();
  cache.set(file, found);
  if (!existsSync(file)) return found;
  const code = readFileSync(file, "utf8");
  const dir = path.dirname(file);
  for (const [, name, , spec] of code.matchAll(STAR_AS)) {
    const target = resolve(dir, spec);
    if (target != null) found.set(name, target);
  }
  for (const [, , spec] of code.matchAll(STAR)) {
    const target = resolve(dir, spec);
    if (target == null) continue;
    for (const [name, nsFile] of namespacesOf(target, resolve, cache))
      if (!found.has(name)) found.set(name, nsFile);
  }
  return found;
};

const resolveEmitted: Resolve = (dir, spec) =>
  spec.startsWith(".") ? path.resolve(dir, spec) : null;

const resolveSource =
  (src: string): Resolve =>
  (dir, spec) => {
    let base: string;
    if (spec.startsWith("@/")) base = path.join(src, spec.slice(2));
    else if (spec.startsWith(".")) base = path.resolve(dir, spec);
    else return null;
    base = base.replace(/\.js$/, "");
    for (const ext of SOURCE_EXTENSIONS)
      if (existsSync(`${base}${ext}`)) return `${base}${ext}`;
    throw new Error(`${dir}: cannot resolve "${spec}"`);
  };

const posix = (p: string): string => p.split(path.sep).join("/");

const relative = (from: string, to: string): string => {
  const rel = posix(path.relative(from, to));
  return rel.startsWith(".") ? rel : `./${rel}`;
};

const isEntry = (value: unknown): value is ExportEntry =>
  typeof value === "object" &&
  value != null &&
  "default" in value &&
  typeof value.default === "string";

/**
 * The `exports` map that the package at `root` must carry: its `.` entry, a
 * `./package.json` entry, one `./<name>` entry for each of `directories` that points at
 * `./dist/<name>/index.js`, and one `./<namespace>` entry for each namespace that
 * `src/index.ts` exports, which points at the namespace's own file. Other subpaths are
 * sorted. Throws when a directory has no `src/<name>/index.ts`, or when a namespace has
 * the name of a directory.
 */
export const namespaceExports = (
  root: string,
  directories: string[],
): Record<string, unknown> => {
  const src = path.join(root, "src");
  const current: Record<string, unknown> =
    JSON.parse(readFileSync(path.join(root, "package.json"), "utf8")).exports ?? {};
  const entries = new Map<string, unknown>();
  for (const name of directories) {
    if (!existsSync(path.join(src, name, "index.ts")))
      throw new Error(`directory ${name} has no src/${name}/index.ts`);
    entries.set(`./${name}`, {
      types: `./dist/${name}/index.d.ts`,
      default: `./dist/${name}/index.js`,
    });
  }
  const found = namespacesOf(path.join(src, "index.ts"), resolveSource(src), new Map());
  for (const [name, file] of found) {
    const key = `./${name}`;
    if (entries.has(key)) throw new Error(`namespace ${name} has the name of ${key}`);
    const rel = posix(path.relative(src, file)).replace(/\.tsx?$/, "");
    entries.set(key, { types: `./dist/${rel}.d.ts`, default: `./dist/${rel}.js` });
  }
  const sorted = Array.from(entries).sort(([a], [b]) => (a < b ? -1 : 1));
  return {
    ".": current["."],
    "./package.json": "./package.json",
    ...Object.fromEntries(sorted),
  };
};

/**
 * @returns a function that gives the specifier of each namespace a module exports, by
 * namespace name, for a specifier imported by a file in `dir`. It resolves the bare
 * specifiers in PACKAGES from `root`, and relative specifiers against `dir` when
 * `relatives` is set. A namespace of a package that the package does not export as a
 * subpath maps to an error, which a rewrite of an import of it throws.
 */
const createLookup = (root: string, relatives: boolean) => {
  const cache = new Map<string, Namespaces>();
  const require = createRequire(path.join(root, "package.json"));
  const packages = new Map<string, Map<string, string | Error>>();
  const fromPackage = (name: string): Map<string, string | Error> => {
    const cached = packages.get(name);
    if (cached != null) return cached;
    const specs = new Map<string, string | Error>();
    packages.set(name, specs);
    let entry: string;
    try {
      entry = require.resolve(name);
    } catch {
      // A package that does not depend on this one has nothing to rewrite.
      return specs;
    }
    let pkgDir = path.dirname(entry);
    while (!existsSync(path.join(pkgDir, "package.json")))
      pkgDir = path.dirname(pkgDir);
    const exported: Record<string, unknown> =
      JSON.parse(readFileSync(path.join(pkgDir, "package.json"), "utf8")).exports ?? {};
    for (const [ns, file] of namespacesOf(entry, resolveEmitted, cache)) {
      const subpath = exported[`./${ns}`];
      const rel = `./${posix(path.relative(pkgDir, file))}`;
      specs.set(
        ns,
        isEntry(subpath) && subpath.default === rel
          ? `${name}/${ns}`
          : new Error(`${name} must export "./${ns}" as ${rel} for namespace ${ns}`),
      );
    }
    return specs;
  };
  return (spec: string, dir: string): Map<string, string | Error> | undefined => {
    if (PACKAGES.includes(spec)) return fromPackage(spec);
    if (!relatives || !spec.startsWith(".")) return undefined;
    const ns = namespacesOf(path.resolve(dir, spec), resolveEmitted, cache);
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
      else if (target instanceof Error) throw target;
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
 * `outDir` to a namespace import of the module that holds it: the file for a relative
 * import, and the namespace's subpath for the packages in PACKAGES, resolved from
 * `root`.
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
    renderChunk: (code, _chunk, _options, { magicString }) => {
      lookup ??= createLookup(root, false);
      const edits = editsOf(code, root, lookup);
      if (edits.length === 0) return null;
      if (magicString == null)
        throw new Error("Rolldown gave the chunk no magicString");
      for (const { start, end, content } of edits)
        magicString.overwrite(start, end, content);
      return magicString;
    },
  };
};
