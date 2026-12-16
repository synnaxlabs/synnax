// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { SatteriAstroData } from "@astrojs/markdown-satteri";
import type { HastPluginDefinition, HastVisitorContext } from "satteri";

import { choice } from "@/components/client/choice";

interface Node {
  type: string;
  name?: string | null;
  attributes?: { name?: string; value?: unknown }[];
  children?: Node[];
}

// An attribute holds a string, or an expression such as exclude={["console"]}.
const attribute = (node: Node, name: string): string | undefined => {
  const value = node.attributes?.find((a) => a.name === name)?.value;
  if (typeof value === "string") return value;
  if (value != null && typeof value === "object" && "value" in value)
    return String(value.value);
  return undefined;
};

const astro = (ctx: HastVisitorContext): SatteriAstroData => {
  if (ctx.data.astro == null) throw new Error("clients runs only in Astro");
  return ctx.data.astro;
};

/**
 * Stores `frontmatter.clients`: the clients that the `Client.Tabs` blocks of a page
 * fill, in tab order. The page picker offers them.
 */
export const clients = (): HastPluginDefinition => {
  const found = new Set<string>();
  return {
    name: "clients",
    mdxJsxFlowElement: {
      filter: ["Client.Tabs"],
      visit: (node) => {
        const excluded = [...(attribute(node, "exclude") ?? "").matchAll(/"(\w+)"/g)];
        for (const child of (node as Node).children ?? []) {
          const slot = attribute(child, "slot");
          if (slot != null && excluded.every(([, key]) => key !== slot))
            found.add(slot);
        }
      },
    },
    after: (_, ctx) => {
      const filled = choice.CLIENTS.filter((c) => found.has(c));
      if (filled.length > 0) astro(ctx).frontmatter.clients = filled;
    },
  };
};
