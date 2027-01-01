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
    vectors.read("niDevices", ni.device.deviceZ, ni.device.whereZ),
    () => {
      const client = createTestClient();
      let racks = new Map<number, number>();
      const keys = new Map<string, string>();
      const names = new Map<string, string>();
      const serials = new Map<string, string>();
      const chassis = new Map<string, string>();
      return {
        client,
        target: "/ni/device/retrieve",
        prepare: async (records) => {
          racks = await vectors.createRacks(
            client,
            records.map(([, d]) => d.rack),
          );
          records.forEach(([, d]) => keys.set(d.key, uuid.create()));
          // Names and serials are unique on a Core, so each run appends digits, which
          // keep the vector prefixes and add no letters for a contains case to match.
          const run = TimeStamp.now().valueOf().toString();
          records.forEach(([, { name, serial }]) => {
            [name, name.toLowerCase()].forEach((n) => names.set(n, `${n} ${run}`));
            if (serial != null) serials.set(serial, `${serial}_${run}`);
          });
          const holders = new Map<string, number>();
          records.forEach(([, d]) => {
            if (d.chassis != null) holders.set(d.chassis, racks.get(d.rack) ?? d.rack);
          });
          const created = await client.ni.chassis.create(
            [...holders].map(([key, rack]) => ({
              rack,
              name: `where-chassis-${key}-${run}`,
              resourceName: uuid.create(),
              model: "cDAQ-9178",
            })),
          );
          [...holders.keys()].forEach((key, i) => chassis.set(key, created[i].key));
          return {
            keys: new Map(
              records.map(([alias, d]) => [alias, keys.get(d.key) ?? d.key]),
            ),
            values: new Map<unknown, unknown>([
              ...racks,
              ...keys,
              ...names,
              ...serials,
              ...chassis,
            ]),
          };
        },
        write: async (records) => {
          await client.ni.devices.create(
            records.map(([, { status: _, ...d }]) => ({
              ...d,
              key: keys.get(d.key),
              name: names.get(d.name) ?? d.name,
              rack: racks.get(d.rack) ?? d.rack,
              ...(d.chassis != null && { chassis: chassis.get(d.chassis) }),
              ...(d.serial != null && { serial: serials.get(d.serial) }),
            })),
          );
        },
        watch: (where) => client.ni.devices.watch({ where }),
      };
    },
  );
});

describeListOrder((client) => client.ni.devices);
