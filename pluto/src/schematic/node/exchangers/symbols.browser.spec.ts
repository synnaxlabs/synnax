// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { color } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { active, draw, find, MEDIUM } from "@/schematic/node/symboltest";

describe("Exchangers", () => {
  it.each(["heat_exchanger_m", "heat_exchanger_plate", "heat_exchanger_coil"])(
    "should draw the media and the walls of %s in the node color",
    async (name) => {
      const container = await draw(name, new Map());
      const wall = await find(container, ".pluto-exchanger__wall");
      const medium = await find(container, ".pluto--solid");
      await vi.waitFor(() =>
        expect(computed(wall, "stroke")).toBe(resolve(color.hex(MEDIUM), "stroke")),
      );
      expect(computed(medium, "fill")).toBe(resolve(color.hex(MEDIUM), "fill"));
    },
  );

  it("should light the air cooler's fan only while it runs", async () => {
    const rest = resolve("var(--pluto-gray-l9)", "stroke");
    const stopped = await find(
      await draw("heat_exchanger_air_cooled", active(0)),
      ".pluto-exchanger__rotor",
    );
    await vi.waitFor(() => expect(computed(stopped, "stroke")).toBe(rest));
    const running = await find(
      await draw("heat_exchanger_air_cooled", active(1)),
      ".pluto-exchanger__rotor",
    );
    await vi.waitFor(() => expect(computed(running, "stroke")).not.toBe(rest));
  });
});
