// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { location } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { createSynnaxWrapper } from "@/testutil";
import { gauge } from "@/vis/gauge/aether";
import { input } from "@/vis/input/aether";
import { scale } from "@/vis/scale/aether";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { symbolNode } from "@/vis/symbolNode/aether";
import { value } from "@/vis/value/aether";

const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: {
    ...gauge.REGISTRY,
    ...input.REGISTRY,
    ...scale.REGISTRY,
    ...setpoint.REGISTRY,
    ...stateIndicator.REGISTRY,
    ...stringValue.REGISTRY,
    ...symbolNode.REGISTRY,
    ...value.REGISTRY,
  },
});

// These draw their label in their body, or draw none.
const NO_SLOT = new Set<string>(["button", "off_page_reference", "text_box"]);

// The schema of each variant drops the fields that it does not have.
const createConfig = (variant: Node.Variant, fields: object = {}): Node.Config =>
  schematic.nodeConfigZ.parse({
    variant,
    spec: { type: "builtin", name: "gate_valve" },
    ...fields,
  });

const VARIANTS = schematic.nodeConfigTypeZ.options.filter(
  (v) => !NO_SLOT.has(v) && Node.isLabeled(createConfig(v)),
);

describe("Schematic.Node.labelSide", () => {
  it.each(VARIANTS)("should be the side that a turned %s draws its label on", (v) => {
    for (const orientation of location.OUTER_LOCATIONS)
      for (const mirrored of [false, true]) {
        const config = createConfig(v, {
          orientation,
          mirrored,
          places: { items: [{ item: "label", side: "left" }] },
        });
        if (!Node.isLabeled(config)) throw new Error(`${v} has no label`);
        const Symbol = Node.resolveSpec(v).Node;
        const { container, unmount } = render(
          <Wrapper>
            <ReactFlowProvider>
              <Haul.Provider>
                <Symbol
                  nodeKey="n"
                  name="Vent"
                  selected={false}
                  config={config}
                  onNameChange={() => {}}
                  onConfigChange={() => {}}
                />
              </Haul.Provider>
            </ReactFlowProvider>
          </Wrapper>,
        );
        const slot = container
          .querySelector(".pluto-symbol__label")
          ?.closest(".pluto-grid__item");
        const side = Node.labelSide(config);
        expect(slot?.classList, `${orientation} ${mirrored}`).toContain(
          `lyra--location-${side}`,
        );
        unmount();
      }
  });
});
