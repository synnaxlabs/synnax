// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** Where the paths of channels start. */
export interface PathOptions {
  /** The name of the project that holds the channels. Without it, they are global. */
  project?: string;
}

const LINE = "\n";

// A string literal of JSON is one of Python and of TypeScript too.
const listOf = (paths: readonly string[], indent: string): string =>
  paths.length === 1
    ? JSON.stringify(paths[0])
    : ["[", ...paths.map((path) => `${indent}${JSON.stringify(path)},`), "]"].join(
        LINE,
      );

/** Python code that retrieves the channels at the paths. */
export const pythonCode = (
  paths: readonly string[],
  { project }: PathOptions = {},
): string => {
  const name = paths.length === 1 ? "ch" : "channels";
  const option = project == null ? "" : `, project=${JSON.stringify(project)}`;
  return `${name} = client.channels.retrieve(${listOf(paths, "    ")}${option})`;
};

/** TypeScript code that retrieves the channels at the paths. */
export const typescriptCode = (
  paths: readonly string[],
  { project }: PathOptions = {},
): string => {
  const name = paths.length === 1 ? "ch" : "channels";
  const option = project == null ? "" : `, { project: ${JSON.stringify(project)} }`;
  return `const ${name} = await client.channels.retrieve(${listOf(paths, "  ")}${option});`;
};
