// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Pair } from "@/feature/cluster/members";
import { Panel } from "@/feature/cluster/Panel";
import type { Target } from "@/feature/cluster/Picture";
import { createLoad, createMember } from "@/feature/cluster/testutil";
import { renderWithConsole } from "@/testutil";

const PAIR: Pair = {
  key: "link",
  ends: ["Turbine hall", "Pump room"],
  state: "connected",
  message: "Connected",
  delay: TimeSpan.milliseconds(41),
};

const renderPanel = async (chosen: Target): Promise<void> => {
  const load = createLoad({ disk: undefined });
  await renderWithConsole(
    <Panel
      cluster={{
        members: [createMember("Turbine hall"), createMember("Pump room", { load })],
        pairs: [PAIR],
      }}
      links={[]}
      now={TimeStamp.now()}
      chosen={chosen}
      onChoose={vi.fn()}
      onLit={vi.fn()}
    />,
  );
};

/** The text beside the name of a fact. */
const valueOf = (name: string): string | null | undefined =>
  screen.getByText(name).nextElementSibling?.textContent;

describe("Panel", () => {
  it.each([
    ["the used space of a Core with a disk", "Turbine hall", "60 GB of 100 GB"],
    ["that a Core with no disk reports none", "Pump room", "Not reported"],
  ])("should say %s", async (_, key, space) => {
    await renderPanel({ type: "core", key });
    expect(valueOf("Disk")).toBe(space);
    expect(valueOf("Memory")).toBe("20%");
    expect(valueOf("CPU")).toBe("10%");
  });

  it("should say the delay of a link", async () => {
    await renderPanel({ type: "link", key: PAIR.key });
    expect(valueOf("Delay")).toBe("41 ms");
  });
});
