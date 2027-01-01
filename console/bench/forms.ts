// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { setTimeout } from "node:timers/promises";

import { schematic } from "@synnaxlabs/client";

import type { Scenario } from "./scenario.ts";

// The two symbols whose property forms draw the most elements.
const FORMS = ["polygon", "cylinder"];

// The size of a large real schematic. The cost of an action in the toolbar follows the
// size of the page around it.
const SYMBOLS = 300;
const PER_LINE = 20;
const BUILTINS = ["valve", "gate_valve", "pump", "check_valve"];

const KEYS = "12345678";
const MOVES = 60;
const FRAME = 16;

// The Layers panel lists the last element first, so the two forms stay in view there.
const createNodes = () => [
  ...Array.from({ length: SYMBOLS }, (_, i) => ({
    key: `s${i}`,
    name: `Element s${i}`,
    position: { x: (i % PER_LINE) * 110, y: 300 + Math.floor(i / PER_LINE) * 90 },
    config: schematic.nodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name: BUILTINS[i % BUILTINS.length] },
    }),
  })),
  ...FORMS.map((variant, i) => ({
    key: variant,
    name: variant,
    position: { x: 800 + i * 220, y: 0 },
    config: schematic.nodeConfigZ.parse({ variant }),
  })),
];

const createPipes = () =>
  Array.from({ length: SYMBOLS }, (_, i) => i)
    .filter((i) => i % PER_LINE !== 0)
    .map((i) => ({
      key: `e${i}`,
      source: { node: `s${i - 1}`, param: "2" },
      target: { node: `s${i}`, param: "1" },
      config: schematic.edgeConfigZ.parse({ variant: "pipe" }),
    }));

/** The largest property forms in the toolbar of a large schematic. */
export const forms: Scenario = {
  create: async (client) => {
    const name = `Bench ${crypto.randomUUID()}`;
    const project = await client.projects.create({ name });
    const { key } = await client.schematics.create({
      name,
      project: project.key,
      nodes: createNodes(),
      edges: createPipes(),
    });
    await client.panels.create({
      name,
      project: project.key,
      root: {
        variant: "leaf",
        tabs: [{ variant: "resource", resource: schematic.resourceID(key) }],
      },
    });
    return name;
  },
  open: async (page) => {
    await page.locator(".react-flow__node").first().waitFor();
    const pane = page.locator(".react-flow__pane");
    const form = page.locator(".console-schematic__properties");
    const handle = page.locator(
      ".lyra-resize.lyra--location-bottom > .lyra-resize__handle",
    );
    await page.getByRole("menuitem", { name: "Component", exact: true }).click();
    await page.getByRole("tab", { name: "Properties" }).click();
    await form.waitFor();
    const name = form.locator("input:not([type=checkbox])").first();
    // Typing renames the element, so the place in the list finds it, not the name.
    const items = page.locator(".console-schematic-layers .lyra-list__item");
    const pick = async (key: string) =>
      await items.nth(FORMS.length - 1 - FORMS.indexOf(key)).click();
    const clear = async () => {
      const box = await pane.boundingBox();
      if (box == null) throw new Error("the schematic has no pane");
      await pane.click({ position: { x: box.width - 20, y: box.height - 20 } });
    };
    const drag = async () => {
      const box = await handle.first().boundingBox();
      if (box == null) throw new Error("the toolbar has no resize handle");
      const [x, y] = [box.x + box.width / 2, box.y + box.height / 2];
      await page.mouse.move(x, y);
      await page.mouse.down();
      for (let i = 1; i <= MOVES; i++) {
        await page.mouse.move(x, y - 4 * Math.min(i, MOVES - i));
        await setTimeout(FRAME);
      }
      await page.mouse.up();
    };
    return [
      { name: "open", steps: 1, reset: clear, act: () => pick("polygon") },
      {
        name: "switch",
        steps: 1,
        reset: () => pick("cylinder"),
        act: () => pick("polygon"),
      },
      {
        name: "type",
        steps: KEYS.length,
        reset: async () => {
          await name.click();
          await name.selectText();
        },
        act: () => name.pressSequentially(KEYS, { delay: 30 }),
      },
      {
        name: "resize",
        steps: MOVES,
        smooth: true,
        reset: () => pick("polygon"),
        act: drag,
      },
    ];
  },
};
