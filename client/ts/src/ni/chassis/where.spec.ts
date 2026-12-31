// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp, uuid } from "@synnaxlabs/x";
import { describe } from "vitest";

import { ni } from "@/ni";
import { describeListOrder } from "@/ni/testutil";
import { createTestClient } from "@/testutil";
import { vectors } from "@/testutil/vectors";

describe("Where", () => {
  vectors.itFiltersLive(
    vectors.read("niChassis", ni.chassis.chassisZ, ni.chassis.whereZ),
    () => {
      const client = createTestClient();
      let racks = new Map<number, number>();
      const keys = new Map<string, string>();
      const names = new Map<string, string>();
      return {
        client,
        target: "/ni/chassis/retrieve",
        prepare: async (records) => {
          racks = await vectors.createRacks(
            client,
            records.map(([, d]) => d.rack),
          );
          records.forEach(([, d]) => keys.set(d.key, uuid.create()));
          // Digits keep the vector prefixes, and add no letters for a contains case to
          // match.
          const suffix = TimeStamp.now().valueOf().toString();
          records.forEach(([, { name }]) =>
            [name, name.toLowerCase()].forEach((n) => names.set(n, `${n} ${suffix}`)),
          );
          return {
            keys: new Map(
              records.map(([alias, d]) => [alias, keys.get(d.key) ?? d.key]),
            ),
            values: new Map<unknown, unknown>([...racks, ...keys, ...names]),
          };
        },
        write: async (records) => {
          await client.ni.chassis.create(
            records.map(([, { status: _, ...d }]) => ({
              ...d,
              key: keys.get(d.key),
              name: names.get(d.name) ?? d.name,
              rack: racks.get(d.rack) ?? d.rack,
            })),
          );
        },
        watch: (where) => client.ni.chassis.watch({ where }),
      };
    },
  );
});

describeListOrder((client) => client.ni.chassis);
