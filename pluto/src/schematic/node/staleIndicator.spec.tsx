// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import type { record } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { aether } from "@/aether/aether";
import { Gauge } from "@/schematic/node/general/gauge";
import { Readout } from "@/schematic/node/general/readout";
import { Scale } from "@/schematic/node/general/scale";
import { Tank } from "@/schematic/node/vessels/tank";
import { createSynnaxWrapper } from "@/testutil";
import { gauge } from "@/vis/gauge/aether";
import { level } from "@/vis/level/aether";
import { readout } from "@/vis/readout/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";

const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: {
    ...stalenessTest.createRegistry(readout.Numeric.TYPE, readout.Numeric.z),
    ...stalenessTest.createRegistry(gauge.Gauge.TYPE, gauge.Gauge.z),
    ...stalenessTest.createRegistry(level.Level.TYPE, level.Level.z),
  },
  telemFactories: [],
});

// Stands in for a worker component whose channel has sent nothing.
const createSilentRegistry = <S extends z.ZodType<record.Unknown>>(
  type: string,
  schema: S,
): aether.ComponentRegistry => ({
  [type]: class extends aether.Leaf<S> {
    override schema = schema;
  },
});

const SilentWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: {
    ...createSilentRegistry(readout.Numeric.TYPE, readout.Numeric.z),
    ...createSilentRegistry(gauge.Gauge.TYPE, gauge.Gauge.z),
    ...createSilentRegistry(level.Level.TYPE, level.Level.z),
  },
  telemFactories: [],
});

const NODE = {
  nodeKey: "n1",
  selected: false,
  onNameChange: () => {},
  onConfigChange: () => {},
};

const READOUTS: Array<[string, (name: string) => ReactElement]> = [
  [
    "readout",
    (name) => (
      <Readout.spec.Node
        {...NODE}
        name={name}
        config={schematic.readoutNodeConfigZ.parse({ variant: "readout", channel: 1 })}
      />
    ),
  ],
  [
    "gauge",
    (name) => (
      <Gauge.spec.Node
        {...NODE}
        name={name}
        config={schematic.gaugeNodeConfigZ.parse({ variant: "gauge", channel: 1 })}
      />
    ),
  ],
  [
    "scale",
    (name) => (
      <Scale.spec.Node
        {...NODE}
        name={name}
        config={schematic.scaleNodeConfigZ.parse({ variant: "scale", channel: 1 })}
      />
    ),
  ],
  [
    "tank",
    (name) => (
      <Tank.spec.Node
        {...NODE}
        name={name}
        config={schematic.tankNodeConfigZ.parse({ variant: "tank", channel: 1 })}
      />
    ),
  ],
];

describe.each(READOUTS)("Stale indicator on a %s", (_, node) => {
  it.each([
    ["its name", "PT-1", ".pluto-symbol__label-item"],
    ["its body without a name", "", ".pluto-drag-handle"],
  ])("should show beside %s", async (_, name, holder) => {
    const { findByRole } = render(
      <Wrapper>
        <ReactFlowProvider>{node(name)}</ReactFlowProvider>
      </Wrapper>,
    );
    const indicator = await findByRole("img", { name: "Stale" });
    expect(indicator.closest(`${holder} > .pluto-node-indicator`)).not.toBeNull();
  });
});

describe.each(READOUTS)("Unknown indicator on a %s", (_, node) => {
  it("should show for a channel that has sent nothing", async () => {
    const { findByRole } = render(
      <SilentWrapper>
        <ReactFlowProvider>{node("PT-1")}</ReactFlowProvider>
      </SilentWrapper>,
    );
    expect(await findByRole("img", { name: "Unknown" })).toBeTruthy();
  });
});
