// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe } from "vitest";

import { link } from "@/link";
import { createTestClient } from "@/testutil";
import { vectors } from "@/testutil/vectors";

describe("Where", () => {
  vectors.itFiltersLive(vectors.read("links", link.linkZ, link.whereZ), () => {
    const client = createTestClient();
    const keys = new Map<string, string>();
    const names = new Map<string, string>();
    let secret = "";
    const keyOf = (key: string): string => keys.get(key) ?? key;
    return {
      client,
      target: "/link/retrieve",
      prepare: async (records) => {
        // A Core with no name holds no link.
        await client.core.rename("Core B");
        ({ key: secret } = await client.secrets.create({
          name: uniqueName("API key"),
          source: "stored",
          value: "key",
        }));
        const role = await client.access.roles.create({ name: uniqueName("Links") });
        const suffix = TimeStamp.now().valueOf().toString();
        for (const [, { key, name, route }] of records) {
          keys.set(key, uuid.create());
          [name, name.toLowerCase()].forEach((n) => names.set(n, `${n} ${suffix}`));
          if (route.type !== "answer") continue;
          const user = await client.users.create({
            name: uniqueName("Link"),
            role: role.key,
          });
          keys.set(route.user, user.key);
        }
        return {
          keys: new Map(records.map(([alias, { key }]) => [alias, keyOf(key)])),
          values: new Map<unknown, unknown>([...keys, ...names]),
        };
      },
      write: async (records) => {
        await client.links.create(
          records.map(([, { key, name, route }]) => ({
            key: keyOf(key),
            name: names.get(name) ?? name,
            route:
              route.type === "answer" ? { ...route, user: keyOf(route.user) } : route,
            secret,
          })),
        );
      },
      watch: (where) => client.links.watch({ where }),
    };
  });
});
