// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import type { secret } from "@/secret";
import { countRequests, createTestClient, RECONCILE_RETRY } from "@/testutil";

/** Longer than the debounce of a refetch and the trip to the Core. */
const REFETCH_WINDOW = TimeSpan.milliseconds(500);

const writer = createTestClient();

describe("a watched list of secrets with uses", () => {
  it(
    "should not fetch again when another client creates a secret that it does not match",
    { retry: RECONCILE_RETRY },
    async () => {
      const prefix = id.create();
      await writer.secrets.create({
        name: `${prefix}-0`,
        source: "stored",
        value: "a",
      });
      const client = createTestClient();
      const count = await countRequests(client);
      const list = client.secrets.watch({
        name: { startsWith: prefix },
        includeUses: true,
      });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await writer.secrets.create({ name: id.create(), source: "stored", value: "a" });
      await sleep.sleep(REFETCH_WINDOW);
      const reads = count
        .to("/secret/retrieve")
        .filter((req) => JSON.stringify(req).includes(prefix));
      expect(reads).toHaveLength(1);
    },
  );

  it(
    "should list a secret that another client creates and that it matches",
    { retry: RECONCILE_RETRY },
    async () => {
      const prefix = id.create();
      await writer.secrets.create({
        name: `${prefix}-0`,
        source: "stored",
        value: "a",
      });
      const client = createTestClient();
      const list = client.secrets.watch({
        name: { startsWith: prefix },
        includeUses: true,
      });
      let latest: secret.Secret[] = [];
      onTestFinished(list.onChange((w) => (latest = w?.records ?? [])));
      await list.retrieve();
      await writer.secrets.create({
        name: `${prefix}-1`,
        source: "stored",
        value: "a",
      });
      await expect
        .poll(() => latest.map(({ name }) => name).sort())
        .toEqual([`${prefix}-0`, `${prefix}-1`]);
      expect(latest.map(({ uses }) => uses)).toEqual([[], []]);
    },
  );
});
