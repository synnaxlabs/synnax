// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { mdxToJs } from "satteri";
import { describe, expect, it } from "vitest";

import { clients } from "@/util/clients";

const compile = async (source: string): Promise<unknown> => {
  const astro = {
    frontmatter: {},
    headings: [],
    localImagePaths: new Set<string>(),
    remoteImagePaths: new Set<string>(),
  };
  const { data } = await mdxToJs(source, { hastPlugins: [clients], data: { astro } });
  return data.astro?.frontmatter.clients;
};

const block = (slots: string[], props = ""): string =>
  [
    `<Client.Tabs${props}>`,
    ...slots.map((s) => `  <Fragment slot="${s}">\n\n${s} text\n\n  </Fragment>`),
    "</Client.Tabs>",
  ].join("\n\n");

describe("clients", () => {
  it("should list the clients that a block fills, in tab order", async () => {
    expect(await compile(block(["typescript", "console", "python"]))).toEqual([
      "console",
      "python",
      "typescript",
    ]);
  });

  it("should join the clients of every block on the page", async () => {
    const page = `${block(["python"])}\n\n${block(["arc", "typescript"])}`;
    expect(await compile(page)).toEqual(["python", "typescript", "arc"]);
  });

  it("should leave out an excluded client", async () => {
    expect(
      await compile(block(["console", "python"], ' exclude={["console"]}')),
    ).toEqual(["python"]);
  });

  it("should list no clients for a page without client tabs", async () => {
    expect(await compile("## Install\n\nNo tabs here.")).toBeUndefined();
  });

  it("should ignore the slots of other tab blocks", async () => {
    expect(
      await compile(
        '<Platform.Tabs>\n\n<Fragment slot="linux">\n\nx\n\n</Fragment>\n\n</Platform.Tabs>',
      ),
    ).toBeUndefined();
  });
});
