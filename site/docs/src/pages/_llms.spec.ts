// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import type { APIContext } from "astro";
import { describe, expect, it, vi } from "vitest";

import { GET } from "@/pages/llms.txt";

vi.mock("@/util/pages", () => {
  const page = (route: string, title: string) => ({
    route,
    title,
    description: `${title}.`,
  });
  return {
    PAGES: [
      page("/reference", "Overview"),
      page("/reference/control/arc", "Arc"),
      page("/reference/control/arc/reference", "Language reference"),
      page("/reference/control/arc/reference/syntax", "Syntax"),
    ],
    POSTS: [],
  };
});

vi.mock("@/pages/_nav", () => ({
  REFERENCE_PAGES: [
    {
      key: "get-started",
      name: "Get started",
      children: [{ href: "/reference/", name: "Overview" }],
    },
    {
      key: "control",
      name: "Control",
      children: [
        {
          key: "arc",
          name: "Arc",
          children: [
            { href: "/reference/control/arc", name: "Overview" },
            {
              href: "/reference/control/arc/reference",
              name: "Language reference",
              children: [
                { href: "/reference/control/arc/reference/syntax", name: "Syntax" },
              ],
            },
          ],
        },
      ],
    },
  ],
}));

const sections = async (): Promise<Array<[string, string[]]>> => {
  const res = await GET({ site: new URL("https://docs.synnaxlabs.com") } as APIContext);
  return (await res.text())
    .split(/^## /m)
    .slice(1)
    .map((section) => {
      const [heading, ...lines] = section.split("\n");
      const titles = lines
        .filter((line) => line.startsWith("- ["))
        .map((line) => line.slice(3, line.indexOf("]")));
      return [heading, titles];
    });
};

describe("llms.txt", () => {
  it("should list each section once, with its pages", async () => {
    expect((await sections()).map(([heading]) => heading)).toEqual([
      "Get started",
      "Control",
      "Optional",
    ]);
  });

  it("should list the page of a nav group that has a page in its section", async () => {
    expect(Object.fromEntries(await sections()).Control).toEqual([
      "Arc: Arc",
      "Arc: Language reference",
      "Arc > Language reference: Syntax",
    ]);
  });
});
