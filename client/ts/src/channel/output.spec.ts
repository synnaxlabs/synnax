// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { createTestClient, waitForStreamLive } from "@/testutil";

const writer = createTestClient();

describe.each([true, false])("lists that match calculated=%s", (calculated) => {
  it.each(["create", "delete"])(
    "should update on calculation %s without a data type change",
    async (action) => {
      const name = id.create();
      const { key } = await writer.channels.create({
        name,
        dataType: DataType.INT64,
        virtual: true,
      });
      const create = () =>
        writer.calculations.create({ output: key, expression: "return 2" });
      const prior = action === "delete" ? await create() : null;
      // A second watch on the same client can put the output in its cache.
      const reader = createTestClient();
      await reader.connect();
      await waitForStreamLive(reader.connection);
      const where = { name: { eq: name }, virtual: !calculated };
      const list = reader.channels.watch({ where });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      const keys = () => list.getCached()?.records.map((ch) => ch.key);
      const startsInList = (prior != null) === calculated;
      expect(keys()).toEqual(startsInList ? [key] : []);
      if (prior == null) await create();
      else await writer.calculations.delete(prior.key);
      await expect.poll(keys).toEqual(startsInList ? [] : [key]);
      const output = await createTestClient().channels.retrieve(key);
      expect(output.dataType.equals(DataType.INT64)).toBe(true);
    },
  );
});
