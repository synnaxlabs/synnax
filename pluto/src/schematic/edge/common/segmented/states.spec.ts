// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { describe, expect, it } from "vitest";

import { Segmented } from "@/schematic/edge/common/segmented";

describe("Line states", () => {
  it("matches the states the Core lists for every line", async () => {
    const lines = await createTestClient().schematics.symbols.retrieveLines();
    expect(lines.map((l) => l.name).sort()).toEqual(
      [...schematic.EDGE_CONFIG_TYPES].sort(),
    );
    for (const { name, states, commands } of lines)
      expect({ name, states, commands }).toEqual({
        name,
        states: Segmented.states(schematic.edgeConfigTypeZ.parse(name)),
        commands: [],
      });
  });

  it.each([
    ["hose", ["active", "contents", "rate"]],
    ["jacketed", ["active", "contents", "rate"]],
    ["pneumatic", ["active", "contents", "rate"]],
    ["hydraulic", ["active", "contents", "rate"]],
    ["capillary", ["contents"]],
    ["electric", ["rate"]],
    ["power", ["rate"]],
    ["vacuum", ["rate"]],
    ["connection", ["rate"]],
    ["data", []],
  ] as const)("retains only the pipe bindings supported by %s", (variant, keys) => {
    const config = schematic.edgeConfigZ.parse({
      variant: "pipe",
      states: [
        { key: "active", source: { type: "local", value: 1 } },
        { key: "contents", source: { type: "local", value: 1 } },
        {
          key: "rate",
          source: { type: "channel", key: 12 },
          bounds: { lower: 0, upper: 8 },
        },
      ],
    });
    expect(Segmented.changeVariant(config, variant)).toEqual({
      ...config,
      variant,
      states: keys.map((k) => config.states.find((b) => b.key === k)),
    });
  });
});
