// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";

import { build, type Plugin } from "vite";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  lib,
  moduleExports,
  namespaceExports,
  type Options,
  publishedExports,
  testCore,
} from "./index.js";

const TSCONFIG = {
  compilerOptions: {
    strict: true,
    target: "ES2022",
    module: "ESNext",
    moduleResolution: "bundler",
    skipLibCheck: true,
    noUncheckedSideEffectImports: false,
    paths: { "@/*": ["./src/*"] },
  },
  include: ["src"],
};

const TSCONFIG_BUILD = {
  extends: "./tsconfig.json",
  compilerOptions: {
    noEmit: false,
    declaration: true,
    emitDeclarationOnly: true,
    rootDir: ".",
  },
};

const TSCONFIG_TRANSPILED = {
  extends: "./tsconfig.json",
  compilerOptions: { noEmit: false, declaration: true, rootDir: "src" },
};

const roots: string[] = [];

const createPackage = (
  files: Record<string, string>,
  { manifest = {}, transpiled = false } = {},
): string => {
  const root = mkdtempSync(path.join(tmpdir(), "vite-plugin-lib-"));
  roots.push(root);
  const all: Record<string, string> = {
    "package.json": JSON.stringify({ type: "module", ...manifest }),
    "tsconfig.json": JSON.stringify(TSCONFIG),
    "tsconfig.build.json": JSON.stringify(
      transpiled ? TSCONFIG_TRANSPILED : TSCONFIG_BUILD,
    ),
    ...files,
  };
  for (const [file, content] of Object.entries(all)) {
    const full = path.join(root, file);
    mkdirSync(path.dirname(full), { recursive: true });
    writeFileSync(full, content);
  }
  return root;
};

const buildPackage = async (root: string, options: Options): Promise<void> => {
  await build({ root, configFile: false, logLevel: "silent", plugins: lib(options) });
};

const emitted = (root: string, file: string): boolean =>
  existsSync(path.join(root, "dist", file));

const read = (root: string, file: string): string =>
  readFileSync(path.join(root, "dist", file), "utf8");

const FLAT = {
  "src/index.ts": 'export * from "@/a";\nexport * from "@/b";\n',
  "src/a.ts": "export const a = 1;\n",
  "src/b.ts": "export const b = 2;\n",
};

afterEach(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

describe("lib", () => {
  it("should bundle the package into one file by default", async () => {
    const root = createPackage(FLAT);
    await buildPackage(root, { name: "pkg" });
    expect(emitted(root, "pkg.js")).toBe(true);
    expect(emitted(root, "a.js")).toBe(false);
  });

  it("should fully specify the imports of bundled declarations", async () => {
    const root = createPackage({
      "src/index.ts": 'export * from "@/a";\nexport * from "./dir";\n',
      "src/a.ts": "export const a = 1;\n",
      "src/dir/index.ts":
        'export { a as b } from "@/a";\nexport type A = typeof import("..").a;\n',
    });
    await buildPackage(root, { name: "pkg" });
    expect(read(root, "src/index.d.ts")).toContain('export * from "./a.js";');
    expect(read(root, "src/index.d.ts")).toContain('export * from "./dir/index.js";');
    expect(read(root, "src/dir/index.d.ts")).toContain('from "../a.js";');
    expect(read(root, "src/dir/index.d.ts")).toContain('import("../index.js")');
  });

  describe("transpiled", () => {
    it("should emit one JavaScript and declaration file per source file", async () => {
      const root = createPackage(FLAT, { transpiled: true });
      await buildPackage(root, { name: "pkg", transpiled: true });
      expect(emitted(root, "index.js")).toBe(true);
      expect(emitted(root, "index.d.ts")).toBe(true);
      expect(emitted(root, "a.js")).toBe(true);
      expect(emitted(root, "b.js")).toBe(true);
    });

    it("should rewrite imports to fully specified relative paths", async () => {
      const root = createPackage(
        {
          "src/index.ts": 'export * from "@/a";\nexport * from "./dir";\n',
          "src/a.ts": "export const a = 1;\n",
          "src/dir/index.ts": 'export { a as b } from "@/a";\n',
        },
        { transpiled: true },
      );
      await buildPackage(root, { name: "pkg", transpiled: true });
      expect(read(root, "index.js")).toContain('export * from "./a.js";');
      expect(read(root, "index.js")).toContain('export * from "./dir/index.js";');
      expect(read(root, "dir/index.js")).toContain('from "../a.js";');
      expect(read(root, "index.d.ts")).toContain('export * from "./a.js";');
    });

    it("should replace each define key in the emitted JavaScript", async () => {
      const root = createPackage(
        {
          "src/index.ts":
            "declare const __VERSION__: string;\n" +
            "export const v = __VERSION__;\n" +
            "const o: Record<string, number> = {};\n" +
            "export const w = o.__VERSION__;\n",
        },
        { transpiled: true },
      );
      await build({
        root,
        configFile: false,
        logLevel: "silent",
        define: { __VERSION__: JSON.stringify("1.2.3") },
        plugins: lib({ name: "pkg", transpiled: true }),
      });
      const code = read(root, "index.js");
      expect(code).toContain('export const v = "1.2.3";');
      expect(code).toContain("export const w = o.__VERSION__;");
    });

    it("should copy stylesheets beside their modules", async () => {
      const root = createPackage(
        {
          "src/index.ts": 'import "./button/Button.css";\nexport const a = 1;\n',
          "src/button/Button.css": ".button { color: red; }\n",
        },
        { transpiled: true },
      );
      await buildPackage(root, { name: "pkg", transpiled: true });
      expect(read(root, "button/Button.css")).toEqual(".button { color: red; }\n");
      expect(read(root, "index.js")).toContain('import "./button/Button.css";');
    });
  });

  it("should emit each module entry and its source files as modules", async () => {
    const root = createPackage(
      {
        "src/a/index.ts": 'export * from "@/a/value";\n',
        "src/a/value.ts": "export const a = 1;\n",
        "src/b/index.ts": 'export * from "@/b/value";\n',
        "src/b/value.ts": "export const b = 2;\n",
      },
      { manifest: { exports: moduleExports(["a", "b"]) }, transpiled: true },
    );
    await buildPackage(root, { name: "pkg", modules: true });
    expect(emitted(root, "a/index.js")).toBe(true);
    expect(emitted(root, "a/value.js")).toBe(true);
    expect(emitted(root, "b/index.js")).toBe(true);
  });

  it("should require a static export when the package has a static directory", async () => {
    const files = {
      "src/a/index.ts": "export const a = 1;\n",
      "static/logo.svg": "<svg />\n",
    };
    const missing = createPackage(files, {
      manifest: { exports: moduleExports(["a"]) },
      transpiled: true,
    });
    await expect(buildPackage(missing, { name: "pkg", modules: true })).rejects.toThrow(
      "package.json exports do not match",
    );
    const present = createPackage(files, {
      manifest: { exports: moduleExports(["a"], true) },
      transpiled: true,
    });
    await buildPackage(present, { name: "pkg", modules: true });
    expect(emitted(present, "a/index.js")).toBe(true);
  });

  describe("reactCompiled", () => {
    const REACT = {
      "src/react.d.ts":
        'declare module "react" { export const useState: <T>(v: T) => [T]; }\n' +
        "declare namespace JSX { interface Element {} " +
        "interface IntrinsicElements { [tag: string]: unknown } }\n",
    };
    const HOOK =
      'import { useState } from "react";\n' +
      "export const useCount = () => { const [n] = useState(0); return { n }; };\n";
    const UNCOMPILABLE =
      'import { useState } from "react";\n' +
      "export const useCount = (n?: number) => {\n" +
      "  const [count] = useState(0);\n" +
      "  n ??= count;\n" +
      "  return { n };\n" +
      "};\n";
    const UNCOMPILABLE_ERROR = "Handle ??= operators in AssignmentExpression";
    const COMPILED = 'from "react/compiler-runtime"';

    const buildBundle = async (
      files: Record<string, string>,
      manifest: Record<string, unknown> = {},
    ): Promise<string> => {
      const root = createPackage({ ...REACT, ...files }, { manifest });
      await build({
        root,
        configFile: false,
        logLevel: "silent",
        plugins: lib({ name: "pkg", reactCompiled: true }),
        build: { rolldownOptions: { external: [/^react/] } },
      });
      return read(root, "pkg.js");
    };

    it("should compile each emitted file and replace JSX files", async () => {
      const root = createPackage(
        {
          ...REACT,
          "src/index.ts": 'export * from "@/Count";\n',
          "src/Count.tsx":
            'import { useState } from "react";\n' +
            "export const Count = () => {\n" +
            "  const [n] = useState(0);\n" +
            "  return <p>{n}</p>;\n" +
            "};\n",
        },
        { transpiled: true },
      );
      await buildPackage(root, { name: "pkg", transpiled: true, reactCompiled: true });
      expect(emitted(root, "Count.jsx")).toBe(false);
      expect(read(root, "Count.js")).toContain(COMPILED);
      expect(read(root, "index.js")).toContain('export * from "./Count.js";');
    });

    it.each([
      ["as", "<"],
      ["as", "<="],
      ["satisfies", "<"],
      ["satisfies", "<="],
    ])("should compile a cast with %s on the left of %s", async (cast, operator) => {
      const code = await buildBundle({
        "src/index.ts":
          'import { useState } from "react";\n' +
          "export const useBelow = (limit: number, value: number) => {\n" +
          "  const [offset] = useState(0);\n" +
          `  return { below: (limit ${cast} number) ${operator} value, offset };\n` +
          "};\n",
      });
      expect(code).toContain(COMPILED);
      expect(code).toContain(`limit ${operator} value`);
    });

    it("should fail on a hook that the compiler cannot compile", async () => {
      const root = createPackage(
        { ...REACT, "src/index.ts": UNCOMPILABLE },
        { transpiled: true },
      );
      await expect(
        buildPackage(root, { name: "pkg", transpiled: true, reactCompiled: true }),
      ).rejects.toThrow(UNCOMPILABLE_ERROR);
    });

    it("should fail a bundled build on a hook that the compiler cannot compile", async () => {
      await expect(buildBundle({ "src/index.ts": UNCOMPILABLE })).rejects.toThrow(
        UNCOMPILABLE_ERROR,
      );
    });

    it("should keep a callback inside a hook built by a factory", async () => {
      const root = createPackage(
        {
          ...REACT,
          "src/index.ts": 'export * from "@/create";\n',
          "src/create.ts":
            'import { useState } from "react";\n' +
            "export const create = (label: string) => {\n" +
            "  const useLabel = () => {\n" +
            "    const [n] = useState(0);\n" +
            "    return { n, read: () => label };\n" +
            "  };\n" +
            "  return useLabel;\n" +
            "};\n",
        },
        { transpiled: true },
      );
      await buildPackage(root, { name: "pkg", transpiled: true, reactCompiled: true });
      const code = read(root, "create.js");
      expect(code).toContain(COMPILED);
      expect(code).toContain("() => label");
    });

    it("should compile a hook wrapped in a type cast", async () => {
      const code = await buildBundle({
        "src/index.ts":
          'import { useState } from "react";\n' +
          "export const useCount = (() => {\n" +
          "  const [n] = useState(0);\n" +
          "  return { n };\n" +
          "}) as () => { n: number };\n",
      });
      expect(code).toContain(COMPILED);
    });

    it("should leave a lowercase Pluto namespace uncompiled", async () => {
      const code = await buildBundle(
        {
          "src/index.ts": 'export * from "@/telem";\n',
          "src/telem/index.ts": 'export * as telem from "@/telem/count";\n',
          "src/telem/count.ts": HOOK,
        },
        { name: "@synnaxlabs/pluto" },
      );
      expect(code).not.toContain(COMPILED);
    });
  });

  describe("namespace imports", () => {
    const X = "node_modules/@synnaxlabs/x";
    const X_EXPORTS = {
      ".": { types: "./dist/index.d.ts", default: "./dist/index.js" },
      "./array": {
        types: "./dist/array/external.d.ts",
        default: "./dist/array/external.js",
      },
      "./xy": {
        types: "./dist/spatial/xy/xy.d.ts",
        default: "./dist/spatial/xy/xy.js",
      },
    };
    const X_PACKAGE = {
      [`${X}/package.json`]: JSON.stringify({
        name: "@synnaxlabs/x",
        type: "module",
        exports: X_EXPORTS,
      }),
      [`${X}/dist/index.js`]:
        'export * from "./array/index.js";\nexport * from "./telem/index.js";\n' +
        'export * from "./spatial/index.js";\n',
      [`${X}/dist/index.d.ts`]:
        "export declare namespace array { const toArray: (v: unknown) => unknown[]; }\n" +
        "export declare class TimeStamp {}\n" +
        "export declare namespace xy { const ZERO: number; }\n",
      [`${X}/dist/array/index.js`]: 'export * as array from "./external.js";\n',
      [`${X}/dist/array/external.js`]: "export const toArray = (v) => [v];\n",
      [`${X}/dist/telem/index.js`]: 'export * from "./telem.js";\n',
      [`${X}/dist/telem/telem.js`]: "export class TimeStamp {}\n",
      [`${X}/dist/spatial/index.js`]: 'export * from "./xy/index.js";\n',
      [`${X}/dist/spatial/xy/index.js`]: 'export * as xy from "./xy.js";\n',
      [`${X}/dist/spatial/xy/xy.js`]: "export const ZERO = 0;\n",
    };
    const ARRAY = 'import * as array from "@synnaxlabs/x/array";';

    const buildBundle = async (source: string): Promise<string> => {
      const root = createPackage({ ...X_PACKAGE, "src/index.ts": source });
      await build({
        root,
        configFile: false,
        logLevel: "silent",
        plugins: lib({ name: "pkg" }),
        build: { rolldownOptions: { external: ["@synnaxlabs/x"] } },
      });
      return read(root, "pkg.js");
    };

    const buildTranspiled = async (files: Record<string, string>): Promise<string> => {
      const root = createPackage({ ...X_PACKAGE, ...files }, { transpiled: true });
      await buildPackage(root, { name: "pkg", transpiled: true });
      return root;
    };

    it("should import a named namespace from its own file in a bundle", async () => {
      const code = await buildBundle(
        'import { array } from "@synnaxlabs/x";\n' +
          "export const f = (v: unknown) => array.toArray(v);\n",
      );
      expect(code).toContain(ARRAY);
      expect(code).not.toContain('from "@synnaxlabs/x";');
    });

    it("should fail when the chunk has no magic string", async () => {
      const root = createPackage({
        ...X_PACKAGE,
        "src/index.ts":
          'import { array } from "@synnaxlabs/x";\nexport const f = array.toArray;\n',
      });
      const plugins = lib({ name: "pkg" });
      const plugin = plugins.find(
        (p): p is Plugin =>
          typeof p === "object" &&
          p != null &&
          "name" in p &&
          p.name === "vite-plugin-namespace-imports",
      );
      const renderChunk = plugin?.renderChunk;
      if (plugin == null || typeof renderChunk !== "function")
        throw new Error("expected a renderChunk function");
      plugin.renderChunk = function (code, chunk, options, { chunks }) {
        return renderChunk.call(this, code, chunk, options, { chunks });
      };
      await expect(
        build({
          root,
          configFile: false,
          logLevel: "silent",
          plugins,
          build: { rolldownOptions: { external: ["@synnaxlabs/x"] } },
        }),
      ).rejects.toThrow("Rolldown gave the chunk no magicString");
    });

    it("should keep the plain values of a mixed import", async () => {
      const code = await buildBundle(
        'import { TimeStamp, xy } from "@synnaxlabs/x";\n' +
          "export const f = () => [new TimeStamp(), xy.ZERO];\n",
      );
      expect(code).toContain('import { TimeStamp } from "@synnaxlabs/x";');
      expect(code).toContain('import * as xy from "@synnaxlabs/x/xy";');
    });

    it("should keep the local name of an aliased namespace", async () => {
      const root = await buildTranspiled({
        "src/index.ts":
          'import { array as arr } from "@synnaxlabs/x";\n' +
          "export const f = (v: unknown) => arr.toArray(v);\n",
      });
      expect(read(root, "index.js")).toContain(
        'import * as arr from "@synnaxlabs/x/array";',
      );
    });

    it("should leave a type-only import as it is", async () => {
      const root = await buildTranspiled({
        "src/index.ts":
          'import type { array } from "@synnaxlabs/x";\n' +
          "export type ToArray = typeof array.toArray;\nexport const a = 1;\n",
      });
      expect(read(root, "index.d.ts")).toContain(
        'import type { array } from "@synnaxlabs/x";',
      );
      expect(read(root, "index.js")).not.toContain("@synnaxlabs/x");
    });

    it("should re-export a namespace from its own file", async () => {
      const root = await buildTranspiled({
        "src/index.ts": 'export { array, TimeStamp } from "@synnaxlabs/x";\n',
      });
      const code = read(root, "index.js");
      expect(code).toContain('export { TimeStamp } from "@synnaxlabs/x";');
      expect(code).toContain('export * as array from "@synnaxlabs/x/array";');
    });

    it("should import a namespace of the package from its own file", async () => {
      const root = await buildTranspiled({
        "src/index.ts": 'export * from "@/a";\nexport * from "@/b";\n',
        "src/a/index.ts": 'export * as a from "@/a/a";\n',
        "src/a/a.ts": "export const one = 1;\n",
        "src/b.ts": 'import { a } from "@/a";\nexport const two = a.one + 1;\n',
      });
      expect(read(root, "b.js")).toContain('import * as a from "./a/a.js";');
    });

    const withExports = (exports: Record<string, unknown>, source: string) =>
      createPackage(
        {
          ...X_PACKAGE,
          [`${X}/package.json`]: JSON.stringify({
            name: "@synnaxlabs/x",
            type: "module",
            exports,
          }),
          "src/index.ts": source,
        },
        { transpiled: true },
      );

    it("should reject an import of a namespace the package does not export", async () => {
      const { "./array": _, ...exports } = X_EXPORTS;
      const root = withExports(exports, 'export { array } from "@synnaxlabs/x";\n');
      await expect(
        buildPackage(root, { name: "pkg", transpiled: true }),
      ).rejects.toThrow('@synnaxlabs/x must export "./array"');
    });

    it("should reject a subpath that points at another file", async () => {
      const root = withExports(
        { ...X_EXPORTS, "./array": X_EXPORTS["./xy"] },
        'export { array } from "@synnaxlabs/x";\n',
      );
      await expect(
        buildPackage(root, { name: "pkg", transpiled: true }),
      ).rejects.toThrow('@synnaxlabs/x must export "./array"');
    });

    it("should build when a namespace it does not import has no subpath", async () => {
      const { "./array": _, ...exports } = X_EXPORTS;
      const root = withExports(exports, 'export { xy } from "@synnaxlabs/x";\n');
      await buildPackage(root, { name: "pkg", transpiled: true });
      expect(read(root, "index.js")).toContain(
        'export * as xy from "@synnaxlabs/x/xy";',
      );
    });
  });

  describe("namespaces", () => {
    const SOURCE = {
      "src/index.ts": 'export * from "@/a";\nexport * from "./spatial";\n',
      "src/a/index.ts": 'export * as a from "@/a/external";\n',
      "src/a/external.ts": "export const one = 1;\n",
      "src/spatial/index.ts": 'export * from "@/spatial/external";\n',
      "src/spatial/external.ts": 'export * from "./xy";\n',
      "src/spatial/xy/index.ts": 'export * as xy from "./xy";\n',
      "src/spatial/xy/xy.ts": "export const ZERO = 0;\n",
      "src/testutil/index.ts": "export const helper = 1;\n",
    };
    const ROOT = { types: "./dist/index.d.ts", default: "./dist/index.js" };
    const TESTUTIL = {
      types: "./dist/testutil/index.d.ts",
      default: "./dist/testutil/index.js",
    };
    const EXPORTS = {
      ".": ROOT,
      "./package.json": "./package.json",
      "./a": { types: "./dist/a/external.d.ts", default: "./dist/a/external.js" },
      "./testutil": TESTUTIL,
      "./xy": {
        types: "./dist/spatial/xy/xy.d.ts",
        default: "./dist/spatial/xy/xy.js",
      },
    };

    it("should export each namespace from its own file and each directory", () => {
      const root = createPackage(SOURCE, {
        manifest: { exports: { ".": ROOT, "./gone": "./dist/gone.js" } },
      });
      expect(JSON.stringify(namespaceExports(root, ["testutil"]))).toEqual(
        JSON.stringify(EXPORTS),
      );
    });

    it("should leave out a folder that is not a namespace or a directory", () => {
      const root = createPackage(SOURCE, {
        manifest: { exports: { ".": ROOT, "./testutil": TESTUTIL } },
      });
      expect(namespaceExports(root, [])).not.toHaveProperty("./testutil");
    });

    it("should reject a directory with no index file", () => {
      const root = createPackage(SOURCE, { manifest: { exports: { ".": ROOT } } });
      expect(() => namespaceExports(root, ["testutil", "bench"])).toThrow(
        "directory bench has no src/bench/index.ts",
      );
    });

    it("should reject a namespace with the name of a directory entry", () => {
      const root = createPackage(
        { ...SOURCE, "src/a/index.ts": 'export * as testutil from "@/a/external";\n' },
        { manifest: { exports: { ".": ROOT } } },
      );
      expect(() => namespaceExports(root, ["testutil"])).toThrow(
        "namespace testutil has the name",
      );
    });

    it("should build a package whose exports match its namespaces", async () => {
      const root = createPackage(SOURCE, {
        manifest: { private: true, exports: EXPORTS },
        transpiled: true,
      });
      await buildPackage(root, {
        name: "pkg",
        transpiled: true,
        namespaces: true,
        directories: ["testutil"],
      });
      expect(emitted(root, "spatial/xy/xy.js")).toBe(true);
    });

    it("should reject a package whose exports miss a namespace", async () => {
      const { "./xy": _, ...exports } = EXPORTS;
      const root = createPackage(SOURCE, { manifest: { exports }, transpiled: true });
      await expect(
        buildPackage(root, {
          name: "pkg",
          transpiled: true,
          namespaces: true,
          directories: ["testutil"],
        }),
      ).rejects.toThrow("package.json exports do not match the namespaces");
    });

    it("should leave internal and testutil entries out of the published exports", () => {
      const exports = {
        ...EXPORTS,
        "./a/internal": TESTUTIL,
        "./testutil/core": TESTUTIL,
      };
      expect(Object.keys(publishedExports(exports))).toEqual([
        ".",
        "./package.json",
        "./a",
        "./xy",
      ]);
    });

    it("should build a package that publishes its exports without testutil", async () => {
      const root = createPackage(SOURCE, {
        manifest: {
          exports: EXPORTS,
          publishConfig: { exports: publishedExports(EXPORTS) },
        },
        transpiled: true,
      });
      await buildPackage(root, {
        name: "pkg",
        transpiled: true,
        namespaces: true,
        directories: ["testutil"],
      });
      expect(emitted(root, "testutil/index.js")).toBe(true);
    });

    it("should reject a package whose published exports are stale", async () => {
      const root = createPackage(SOURCE, {
        manifest: { exports: EXPORTS, publishConfig: { exports: { ".": ROOT } } },
        transpiled: true,
      });
      await expect(
        buildPackage(root, {
          name: "pkg",
          transpiled: true,
          namespaces: true,
          directories: ["testutil"],
        }),
      ).rejects.toThrow("publishConfig.exports in");
    });

    it("should reject a package that would publish its test utilities", async () => {
      const root = createPackage(SOURCE, {
        manifest: { exports: EXPORTS },
        transpiled: true,
      });
      await expect(
        buildPackage(root, { name: "pkg", transpiled: true }),
      ).rejects.toThrow("publishConfig.exports in");
    });
  });

  it("should reject a module entry that imports for side effects", async () => {
    const root = createPackage(
      {
        "src/a/index.ts": 'import "./a.css";\nexport const a = 1;\n',
        "src/a/a.css": ".a { color: red; }\n",
      },
      { manifest: { exports: moduleExports(["a"]) }, transpiled: true },
    );
    await expect(buildPackage(root, { name: "pkg", modules: true })).rejects.toThrow(
      "a imports ./a.css",
    );
  });
});

describe("testCore", () => {
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  it("should provide the Core that the environment names", () => {
    vi.stubEnv("SYNNAX_TEST_HOST", "core.local");
    vi.stubEnv("SYNNAX_TEST_PORT", "9190");
    expect(testCore()).toEqual({ synnaxTestCore: { host: "core.local", port: 9190 } });
  });

  it("should provide localhost:9090 when the environment names no Core", () => {
    vi.stubEnv("SYNNAX_TEST_HOST", undefined);
    vi.stubEnv("SYNNAX_TEST_PORT", undefined);
    expect(testCore()).toEqual({ synnaxTestCore: { host: "localhost", port: 9090 } });
  });
});
