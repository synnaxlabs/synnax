// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { elements, hasClass, withClass } from "@synnaxlabs/site-common/testutil/hast";
import type { ComponentProps } from "astro/types";
import type { Element, Root } from "hast";
import { fromHtml } from "hast-util-from-html";
import { describe, expect, it } from "vitest";

import Reference from "@/layouts/Reference.astro";
import { createContainer } from "@/testutil/container";

const ROUTE = "/reference/channels/create";

type Props = ComponentProps<typeof Reference>;

const HEADINGS = [{ depth: 2, slug: "calculated", text: "Calculated channels" }];

const render = async (
  frontmatter: Partial<Props["frontmatter"]> = {},
  headings: Props["headings"] = HEADINGS,
): Promise<Root> => {
  const container = await createContainer("https://docs.synnaxlabs.com");
  const html = await container.renderToString(Reference, {
    request: new Request(new URL(ROUTE, "https://docs.synnaxlabs.com")),
    props: {
      headings,
      frontmatter: {
        title: "Create channels",
        description: "Create channels.",
        url: ROUTE,
        breadcrumbHidden: false,
        onThisPageHidden: false,
        ...frontmatter,
      },
    },
  });
  return fromHtml(html, { fragment: true });
};

const breadcrumbs = async (breadcrumbHidden: boolean): Promise<unknown[]> =>
  withClass(await render({ breadcrumbHidden }), "lyra-breadcrumb__segment").map(
    ({ properties: { href } }) => href,
  );

const only = (node: Root | Element, name: string): Element => {
  const found = withClass(node, name);
  expect(found).toHaveLength(1);
  return found[0];
};

const pickerOptions = (node: Element): unknown[] =>
  elements(node)
    .filter(({ properties: { role } }) => role === "option")
    .map(({ properties: { dataTabKey } }) => dataTabKey);

const feedback = (node: Root | Element): Element[] =>
  elements(node).filter(({ properties }) => properties.dataIsland === "feedback");

describe("Reference", () => {
  it("should let a reader skip the header and the sidebar", async () => {
    const page = await render();
    const { href } = only(page, "skip-link").properties;
    const target = elements(page).find(({ properties: { id } }) => href === `#${id}`);
    expect(target?.tagName).toBe("article");
    const first = elements(page).find(({ tagName }) => tagName === "a");
    expect(first).toBe(only(page, "skip-link"));
  });

  it("should show a breadcrumb", async () => {
    expect(await breadcrumbs(false)).not.toEqual([]);
  });

  it("should hide the breadcrumb when the page sets breadcrumbHidden", async () => {
    expect(await breadcrumbs(true)).toEqual([]);
  });

  // Wide pages show the outline beside the article, and narrow pages in a bar.
  it.each(["on-this-page", "outline-bar"])(
    "should put the pickers of the page above the headings in .%s",
    async (name) => {
      const page = await render({ clients: ["python"], platforms: ["Windows"] });
      const outline = only(page, name);
      expect(pickerOptions(outline)).toEqual(["Windows", "python"]);
      const order = elements(outline).filter(
        (el) => hasClass(el, "docs-picker") || hasClass(el, "on-this-page-menu"),
      );
      expect(order.map((el) => hasClass(el, "docs-picker"))).toEqual([
        true,
        true,
        false,
      ]);
    },
  );

  it.each([
    { name: "after the headings", headings: HEADINGS, dividers: 1 },
    { name: "with no divider on a page with no headings", headings: [], dividers: 0 },
  ])(
    "should show one feedback button at the end of the outline, $name",
    async ({ headings, dividers }) => {
      const page = await render({}, headings);
      const outline = only(page, "on-this-page");
      expect(feedback(page)).toHaveLength(1);
      const last = outline.children.filter(({ type }) => type === "element").at(-1);
      expect(last?.type === "element" ? feedback(last) : []).toHaveLength(1);
      expect(withClass(outline, "lyra-divider")).toHaveLength(dividers);
    },
  );

  it("should show no outline or feedback button when the page hides them", async () => {
    const page = await render({ onThisPageHidden: true });
    expect(withClass(page, "on-this-page")).toEqual([]);
    expect(withClass(page, "outline-bar")).toEqual([]);
    expect(feedback(page)).toEqual([]);
  });
});
