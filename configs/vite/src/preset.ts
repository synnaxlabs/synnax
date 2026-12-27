// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createRequire } from "node:module";

import type { TransformOptions } from "@babel/core";
import { isWorker, plugins } from "@synnaxlabs/eslint-config/compiler";

const require = createRequire(import.meta.url);
export const COMPILER = require.resolve("babel-plugin-react-compiler");

export const OPTIONS = {
  // Outlining moves a callback in a hook or component nested in a factory to module
  // scope, where the factory's bindings are unbound (facebook/react#34901).
  environment: { enableFunctionOutlining: false },
  // A compiled worker function throws "Invalid hook call" on the Aether worker.
  sources: (file: string) => !isWorker(file),
};

/** Fails on any component or hook that the compiler cannot compile. */
export const STRICT = { ...OPTIONS, panicThreshold: "all_errors" };

export interface Options {
  /** Whether a component or hook that the compiler cannot compile is an error. */
  strict: boolean;
}

/**
 * The Babel preset that runs the React Compiler on Synnax code. Babel loads it by path,
 * so a worker thread can load it too: its options hold functions, which cannot go to a
 * thread.
 */
const preset = (_: unknown, { strict }: Options): TransformOptions => ({
  plugins: plugins([COMPILER, strict ? STRICT : OPTIONS]),
});

export default preset;
