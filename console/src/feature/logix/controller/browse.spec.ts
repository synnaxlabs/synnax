// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { describe, expect, it } from "vitest";

import { Logix } from "@/feature/logix";
import {
  createBrowsedController,
  createItem,
  createStructure,
  type ListedTags,
} from "@/feature/logix/testutil";

const client = createTestClient();

/** Searches under the nodes with the names, from the list of all tags. */
const search = async (held: ListedTags, names: string[]) => {
  const { controller, commands } = await createBrowsedController(client, held);
  const { nodes } = await Logix.Controller.browse(client, controller);
  commands.length = 0;
  const { found, missing } = await Logix.Controller.findTags(
    client,
    controller,
    nodes.filter(({ name }) => names.includes(name)),
  );
  return { tags: found.map(({ key }) => key), missing, commands };
};

describe("findTags", () => {
  it("should find each member of an array of structures from one layout", async () => {
    const { tags, missing, commands } = await search(
      {
        tags: [createStructure("Tanks", 300, [2])],
        structures: {
          300: [createItem("Level"), createStructure("Pump", 301)],
          301: [createItem("Speeds", { dims: [2] })],
        },
      },
      ["Tanks"],
    );
    expect(tags).toEqual([
      "Tanks[0].Level",
      "Tanks[0].Pump.Speeds[0]",
      "Tanks[0].Pump.Speeds[1]",
      "Tanks[1].Level",
      "Tanks[1].Pump.Speeds[0]",
      "Tanks[1].Pump.Speeds[1]",
    ]);
    expect(missing).toBeUndefined();
    expect(commands).toHaveLength(2);
  });

  it("should find only the tags of the program", async () => {
    const { tags } = await search(
      {
        tags: [
          createItem("Pressure"),
          createItem("Program:Main.Rate"),
          createItem("Program:MainBackup.Rate"),
        ],
      },
      ["Main"],
    );
    expect(tags).toEqual(["Program:Main.Rate"]);
  });

  it("should name a tag that it leaves out because Synnax does not read its type", async () => {
    const { tags, missing } = await search(
      {
        tags: [createStructure("Batch", 300)],
        structures: {
          300: [
            createItem("Count"),
            { ...createStructure("Name", 4046), type: "STRING" },
            createItem("Span", { type: "LTIME", dataType: "" }),
          ],
        },
      },
      ["Batch"],
    );
    expect(tags).toEqual(["Batch.Count"]);
    expect(missing).toBe(
      "Synnax does not read 2 tags of other types, such as Batch.Name (STRING).",
    );
  });

  it("should stop at 1,000 tags and say so", async () => {
    const { tags, missing } = await search(
      { tags: [createItem("Log", { dims: [1001] })] },
      ["Log"],
    );
    expect(tags).toHaveLength(1000);
    expect(tags.at(-1)).toBe("Log[999]");
    expect(missing).toBe(
      "The search stops at 1,000 tags. Drag smaller parts to add the rest.",
    );
  });

  it("should find 1,000 tags in an array whose list of elements is cut", async () => {
    const { tags, missing } = await search(
      { tags: [createItem("Log", { dims: [10_001] })] },
      ["Log"],
    );
    expect(tags).toHaveLength(1000);
    expect(missing).toBe(
      "The search stops at 1,000 tags. Drag smaller parts to add the rest.",
    );
  });

  it("should find each listed tag of a program when a limit cuts the list", async () => {
    const { tags, missing } = await search(
      {
        tags: [createItem("Program:Main.Rate"), createItem("Program:Main.Speed")],
        truncated: true,
      },
      ["Main"],
    );
    expect(tags).toEqual(["Program:Main.Rate", "Program:Main.Speed"]);
    expect(missing).toBe(
      "A list stopped at a limit, so some tags can be missing. To use a missing tag, add a channel and type the tag.",
    );
  });

  it("should not call exactly 1,000 tags a cut list", async () => {
    const { tags, missing } = await search(
      { tags: [createItem("Log", { dims: [1000] })] },
      ["Log"],
    );
    expect(tags).toHaveLength(1000);
    expect(missing).toBeUndefined();
  });

  it("should not call 1,000 tags cut when only a tag it cannot read follows", async () => {
    const { tags, missing } = await search(
      {
        tags: [createStructure("Batch", 300)],
        structures: {
          300: [
            createItem("Log", { dims: [1000] }),
            { ...createStructure("Name", 4046), type: "STRING" },
          ],
        },
      },
      ["Batch"],
    );
    expect(tags).toHaveLength(1000);
    expect(missing).toBe(
      "Synnax does not read 1 tag of other types, such as Batch.Name (STRING).",
    );
  });

  it("should call 1,000 tags cut when a later structure holds one more", async () => {
    const { tags, missing } = await search(
      {
        tags: [createItem("Log", { dims: [1000] }), createStructure("Tank", 300)],
        structures: { 300: [createItem("Level")] },
      },
      ["Log", "Tank"],
    );
    expect(tags).toHaveLength(1000);
    expect(missing).toBe(
      "The search stops at 1,000 tags. Drag smaller parts to add the rest.",
    );
  });
});
