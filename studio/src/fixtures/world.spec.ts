// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient, testCoreAddress } from "@synnaxlabs/client/testutil";
import { expect, it } from "vitest";

import { testStand } from "@/fixtures";
import { send } from "@/fixtures/testutil";

it("should run the test stand on a Core", { timeout: 60_000 }, async () => {
  const client = createTestClient();
  const stand = await testStand(testCoreAddress());
  try {
    const project = await client.projects.retrieve({ name: stand.project });
    const daq = await client.tasks.retrieve({ name: "Stand DAQ" });
    expect(daq.project).toEqual(project.key);

    const plots = await client.linePlots.retrieve({ projects: [project.key] });
    const plot = plots.find(({ name }) => name === "OX Pressures");
    const pressures = await client.channels.retrieve(["ox_pt_1", "ox_pt_2"]);
    expect(plot?.channels.y1.toSorted()).toEqual(
      pressures.map(({ key }) => key).toSorted(),
    );
    expect(plot?.lines.map(({ label }) => label)).toEqual(["ox_pt_1", "ox_pt_2"]);
    const command = await client.channels.retrieve({
      name: "ox_mpv_cmd",
      includeUses: true,
    });
    expect(command.uses?.map(({ id }) => id.type)).toContain("schematic");

    // One write, so both valves change in the same sample of the stand.
    await send(client, { ox_mpv_cmd: 1, fuel_mpv_cmd: 1 });
    await expect
      .poll(() => stand.logged, { timeout: 15_000 })
      .toEqual(["OX MPV open", "Fuel MPV open"]);
  } finally {
    await stand.stop();
    // The stand's names are fixed, so the next pass on this Core needs them free.
    const sequence = await client.arcs.retrieve({ name: "Ox Coldflow" });
    await client.arcs.delete(sequence.key);
    const daq = await client.tasks.retrieve({ name: "Stand DAQ" });
    await client.tasks.delete(daq.key);
    const card = await client.ni.devices.retrieve({ name: "NI PXIe-6363" });
    await client.ni.devices.delete(card.key);
    await client.racks.delete(card.rack);
    const project = await client.projects.retrieve({ name: stand.project });
    await client.projects.delete(project.key);
    await client.channels.delete(stand.channels);
  }
});
