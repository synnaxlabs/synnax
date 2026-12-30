// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Arc } from "@/feature/arc";

const client = createTestClient();

describe("Arc.TABS restore", () => {
  it("should restore a deleted Arc whose compile filled its channel lists", async () => {
    const { restore } = Arc.TABS[arc.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const [input, output] = await client.channels.create([
      { name: uniqueName("restore_in"), dataType: "float64", virtual: true },
      { name: uniqueName("restore_out"), dataType: "float64", virtual: true },
    ]);
    const a = await client.arcs.create({
      name: uniqueName("restored"),
      type: "automation",
      source: { mode: "text", text: { raw: `${input.name} * 2.0 -> ${output.name}` } },
    });
    await expect
      .poll(async () => (await client.arcs.retrieve(a.key)).reads)
      .toEqual([input.key]);
    await client.arcs.delete(a.key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.arcs.watch(a.key).getCached())).toBe(true),
    );
    // The restore creates the Arc from this record, which holds the lists the Core set.
    const corpse = query.requireCorpse(client.arcs.watch(a.key).getCached());
    expect(corpse.reads).toEqual([input.key]);
    expect(corpse.writes).toEqual([output.key]);
    await restore({ client, resource: arc.resourceID(a.key) });
    const restored = await createTestClient().arcs.retrieve(a.key);
    expect(restored.name).toEqual(a.name);
  });

  it("should say where another Arc holds the name of the deleted Arc", async () => {
    const { restore } = Arc.TABS[arc.TYPE_RESOURCE_ID.type];
    assert(restore != null);
    const name = uniqueName("restored");
    const params = { name, type: "automation", source: { mode: "text" } } as const;
    const a = await client.arcs.create(params);
    await client.arcs.delete(a.key);
    await waitFor(() =>
      expect(query.Deleted.matches(client.arcs.watch(a.key).getCached())).toBe(true),
    );
    await client.arcs.create(params);
    await expect(
      restore({ client, resource: arc.resourceID(a.key) }),
    ).rejects.toMatchObject({
      message: "An Arc with this name already exists in Global",
    });
  });
});
