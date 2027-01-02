// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it } from "vitest";

import { createPathFixtures } from "@/channel/testutil";
import { countRequests, createTestClient, RECONCILE_RETRY } from "@/testutil";

const remote = createTestClient();
const { createChannel, createFolder } = createPathFixtures(remote);

describe("channel path folder reads on a client with a change stream", () => {
  beforeAll(async () => await remote.connect());

  it(
    "should not read again a cached folder whose parent alone the client lacks",
    { retry: RECONCILE_RETRY },
    async () => {
      const outer = await createFolder();
      const inner = await createFolder(outer);
      const ch = await createChannel(inner);
      const client = createTestClient();
      await client.connect();
      // The change stream keeps the cached folder current.
      await client.groups.retrieve({ key: inner.key });
      expect(client.groups.store.has(outer.key)).toBe(false);
      const count = await countRequests(client);
      const res = mustAt(
        await client.channels.retrieve({
          where: { key: { in: [ch.key] } },
          includePath: true,
        }),
        0,
      );
      expect(res.path).toEqual(`${outer.handle}.${inner.handle}.${ch.handle}`);
      const reads = count
        .to("/group/retrieve")
        .filter((req) => JSON.stringify(req).includes(inner.key));
      expect(reads).toEqual([{ where: { ancestorsOf: [inner.key] } }]);
    },
  );
});
