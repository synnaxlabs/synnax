// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { afterAll, describe, expect, it } from "vitest";

import { Arc } from "@/arc";

describe("Arc language", () => {
  const client = createTestClient();
  const created: arc.Key[] = [];

  afterAll(async () => {
    await client.arcs.delete(created);
  });

  const createArc = async (source: arc.New["source"]): Promise<arc.Arc> => {
    const a = await client.arcs.create({
      name: `read_${id.create()}`,
      type: "module",
      source,
    });
    created.push(a.key);
    return a;
  };

  describe("readResource", () => {
    const read = async (id: resource.ID): Promise<string | null | undefined> =>
      await Arc.LANGUAGE.readResource?.(client, id);

    it("should return the text of a module", async () => {
      const raw = "export stage hold {}\n";
      const { key } = await createArc({ mode: "text", text: { raw } });
      expect(await read(arc.resourceID(key))).toEqual(raw);
    });

    it("should return null for an Arc that is a graph", async () => {
      const { key } = await createArc({ mode: "graph" });
      expect(await read(arc.resourceID(key))).toBeNull();
    });

    it("should return null for a record that is not an Arc", async () => {
      expect(await read({ type: "channel", key: "1" })).toBeNull();
    });
  });
});
