// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { aether } from "@synnaxlabs/pluto/ether";
import { box } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Schematic } from "@/feature/schematic";
import {
  createValveNode,
  preloadTab,
  renderSchematic,
  STUB_REGISTRY,
} from "@/feature/schematic/testutil";
import type { Session } from "@/session";

const { Content } = Schematic.TABS[schematic.TYPE_RESOURCE_ID.type];

const legendStateZ = z.looseObject({ states: z.array(z.unknown()) });

// The published ether entry does not export the legend worker, so this one reports one
// subject in control, as the worker does while a sequence runs.
class LegendStub extends aether.Leaf<typeof legendStateZ> {
  static readonly TYPE = "Legend";
  override schema = legendStateZ;
  override afterUpdate(): void {
    if (this.state.states.length > 0) return;
    this.setState((prev) => ({
      ...prev,
      states: [
        {
          subject: { key: "press", name: "Press sequence" },
          resource: 1,
          authority: 100,
          subjectColor: [255, 0, 0, 255],
        },
      ],
    }));
  }
}

// The mosaic hosts a tab in a positioned box, which the legend measures its place from.
const Tab = (): ReactElement => (
  <div style={{ position: "fixed", left: 0, top: 0, width: 1000, height: 600 }}>
    <Content />
  </div>
);

const renderLegend = async (
  sessionState: Partial<Session.Schematic.State>,
): Promise<box.Box> => {
  await renderSchematic(Tab, {
    schematic: {
      nodes: [
        schematic.nodeZ.parse({
          key: "valve",
          position: { x: 0, y: 0 },
          config: createValveNode(),
        }),
      ],
    },
    sessionState,
    additionalRegistry: { ...STUB_REGISTRY, [LegendStub.TYPE]: LegendStub },
    visible: true,
  });
  const name = await screen.findByText("Press sequence");
  const legend = name.closest(".pluto-legend");
  assertDefined(legend, "the subject is in no legend");
  return box.construct(legend);
};

const bottomOf = (el: Element): number => box.bottom(box.construct(el));
const rightOf = (el: Element): number => box.right(box.construct(el));

await preloadTab();

describe("Schematic legend", () => {
  it("should stand below the layers button in edit mode", async () => {
    const legend = await renderLegend({
      editable: true,
      layers: { hidden: true, width: 240 },
    });
    const button = await screen.findByRole("button", { name: "Show layers" });
    expect(box.top(legend)).toBeGreaterThanOrEqual(bottomOf(button));
  });

  it("should stand beside the open layers panel and below the controls in edit mode", async () => {
    const legend = await renderLegend({
      editable: true,
      layers: { hidden: false, width: 240 },
    });
    const panel = (await screen.findByText("Layers")).closest(
      ".console-schematic-layers",
    );
    assertDefined(panel, "the title is in no layers panel");
    expect(box.left(legend)).toBeGreaterThanOrEqual(rightOf(panel));
    // In a narrow pane, the controls reach over the place beside the panel.
    expect(box.top(legend)).toBeGreaterThanOrEqual(
      bottomOf(screen.getByRole("toolbar")),
    );
  });

  it("should keep its stored place in view mode", async () => {
    const legend = await renderLegend({
      editable: false,
      layers: { hidden: false, width: 240 },
    });
    const canvas = document.querySelector(".pluto-diagram__container");
    assertDefined(canvas, "no schematic canvas");
    expect(box.left(legend) - box.left(box.construct(canvas))).toBeCloseTo(24, 0);
  });
});
