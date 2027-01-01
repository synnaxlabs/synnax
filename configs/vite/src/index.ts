// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import path from "path";
import type { PluginOption } from "vite";

import { reactCompiler } from "./compiler.js";
import { declarations } from "./declarations.js";
import { checkExports, checkPublishedExports, packageExports } from "./modules.js";
import { namespaceExports, namespaceImports } from "./namespaces.js";
import { ENTRY, transpile } from "./transpile.js";

export { reactCompiler } from "./compiler.js";
export { type Layer, layers, lyraLayers, plutoLayers } from "./layers.js";
export {
  discoverModules,
  moduleExports,
  packageExports,
  publishedExports,
} from "./modules.js";
export { namespaceExports } from "./namespaces.js";
export { stateClasses } from "./stateClasses.js";

export interface Options {
  name: string;
  /**
   * Whether the package includes its source maps in the npm tarball. Set false for a
   * package whose `files` field excludes them: production builds then write the maps
   * to disk without a sourceMappingURL comment, so the Console build can still chain
   * them and consumers are not pointed at a file the tarball omits.
   * @default true
   */
  publishSourcemaps?: boolean;
  /**
   * Build the package as a subpath-only module set: every `src/<name>/index.ts` is an
   * entry, `package.json` exports must match them, and each entry must only re-export.
   * Implies `transpiled`.
   * @default false
   */
  modules?: boolean;
  /**
   * Whether each source file is transpiled to its own output file instead of bundled,
   * so a consumer's bundler can drop the modules and namespace members it does not
   * use. The package must declare `sideEffects`.
   * @default false
   */
  transpiled?: boolean;
  /**
   * Whether the React Compiler compiles the package's components and hooks, in builds
   * and in specs.
   * @default false
   */
  reactCompiled?: boolean;
  /**
   * Whether the package exports a subpath for each namespace that `src/index.ts`
   * exports, named after the namespace. `package.json` exports must match
   * {@link namespaceExports}. Needs `transpiled`.
   * @default false
   */
  namespaces?: boolean;
  /**
   * The folders under `src/` that the package exports as `./<name>` but that
   * `src/index.ts` does not export. Each needs a `src/<name>/index.ts`. Needs
   * `namespaces`.
   * @default []
   */
  directories?: string[];
}

export const lib = ({
  name,
  publishSourcemaps = true,
  modules = false,
  transpiled = false,
  reactCompiled = false,
  namespaces = false,
  directories = [],
}: Options): PluginOption[] => {
  const prod = isProd();
  console.log(`\x1b[34m Synnax - ${prod ? "Production" : "Development"} mode\x1b[0m`);
  const compiler = reactCompiled ? [reactCompiler()] : [];
  if (modules || transpiled)
    return [
      ...compiler,
      {
        name: "vite-plugin-lib",
        config: () => ({
          resolve: { tsconfigPaths: true },
          build: {
            write: false,
            lib: { name, formats: ["es"], entry: { [name]: ENTRY } },
          },
        }),
        configResolved: (config) => {
          if (modules)
            checkExports(
              config.root,
              packageExports(config.root),
              "the modules under src/",
            );
          if (namespaces)
            checkExports(
              config.root,
              namespaceExports(config.root, directories),
              "the namespaces of src/index.ts",
            );
          checkPublishedExports(config.root);
        },
      },
      transpile(modules, reactCompiled),
    ];
  return [
    ...compiler,
    {
      name: "vite-plugin-lib",
      config: (config) => {
        const root = path.resolve(config.root ?? ".");
        return {
          resolve: { tsconfigPaths: true },
          build: {
            sourcemap: prod && !publishSourcemaps ? "hidden" : true,
            minify: prod,
            lib: {
              name,
              formats: ["es"],
              fileName: (_, entryName) =>
                `${entryName === "index" ? name : entryName}.js`,
              entry: path.join(root, "src/index.ts"),
              ...config.build?.lib,
            },
          },
        };
      },
      // Each Zod copy keeps its own registry, so the consumer's copy must be the only
      // one.
      generateBundle(_, bundle) {
        for (const chunk of Object.values(bundle))
          if (chunk.type === "chunk" && chunk.code.includes("__zod_globalRegistry"))
            this.error(`${chunk.fileName} bundles Zod`);
      },
    },
    namespaceImports(),
    declarations(),
  ];
};

export const isProd = () => process.env.SYNNAX_TS_ENV === "prod";

/**
 * @returns the Vitest `provide` entry that names the Core for live-Core specs:
 * `SYNNAX_TEST_HOST` and `SYNNAX_TEST_PORT` when set, else localhost:9090.
 */
export const testCore = () => ({
  synnaxTestCore: {
    host: process.env.SYNNAX_TEST_HOST ?? "localhost",
    port: Number(process.env.SYNNAX_TEST_PORT ?? 9090),
  },
});
