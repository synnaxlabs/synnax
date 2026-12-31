// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { enumeration } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { color } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { Custom } from "@/schematic/node/common/custom";
import { createAsyncSynnaxWrapper } from "@/testutil";

const VALVE = "0fdb5bf9-8929-4839-84f4-5bc0cda63344";
const NORMALLY_OPEN = "18dd0627-e014-4c38-9fc8-cd077bdf3888";
const RED = color.construct("#ff0000");
const GREEN = color.construct("#00ff00");
// The light theme shows GREEN darker, so it reads on the background.
const BANDED_GREEN = color.construct("#00e800");

describe("Built-in valves whose enumeration entries have colors", () => {
  const client = createTestClient();
  // A second client writes the entries, so the first reads them from the Core.
  const remote = createTestClient();
  let shipped: enumeration.Enumeration[] = [];
  let wrapper: FC<PropsWithChildren>;

  // Each entry of both valve enumerations draws GREEN.
  beforeAll(async () => {
    shipped = (await client.enumerations.retrieveBuiltins()).filter(
      (e) => e.key === VALVE || e.key === NORMALLY_OPEN,
    );
    for (const { key, entries } of shipped) {
      await remote.enumerations.retrieve(key);
      await remote.enumerations.dispatch(key, [
        enumeration.set({
          path: ["entries"],
          value: entries.map((e) => ({ ...e, color: { type: "fixed", value: GREEN } })),
        }),
      ]);
    }
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  afterAll(async () => {
    for (const { key, entries } of shipped)
      await remote.enumerations.dispatch(key, [
        enumeration.set({ path: ["entries"], value: entries }),
      ]);
  });

  const paintsOf = (name: string, defaulted?: ReadonlySet<string>) => {
    const spec = Node.BUILTINS.get(name);
    if (spec == null) throw new Error(`expected a spec for ${name}`);
    return renderHook(
      () =>
        Custom.usePaints(spec, Custom.NO_READINGS, {
          builtin: true,
          nodeColor: RED,
          defaulted,
        }),
      { wrapper },
    ).result;
  };

  it.each(["solenoid_valve", "normally_open_solenoid_valve"])(
    "should draw %s with no source in its color, not its default entry's",
    async (name) => {
      const result = paintsOf(name);
      // The second paint is the medium at rest.
      const paints = [{ stroke: RED }, { selectors: [".pluto--solid"], fill: RED }];
      await waitFor(() => expect(result.current).toEqual(paints));
    },
  );

  it("should stroke a valve with a default of its node in the entry's color", async () => {
    const result = paintsOf("normally_open_solenoid_valve", new Set(["active"]));
    await waitFor(() => expect(result.current[0]).toEqual({ stroke: BANDED_GREEN }));
  });
});
