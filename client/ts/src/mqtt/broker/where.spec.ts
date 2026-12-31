// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { group } from "@/group";
import { mqtt } from "@/mqtt";
import { project } from "@/project";
import { describeCompareCursors } from "@/testutil";
import { vectors } from "@/testutil/vectors";

const LINES = { ...group.MEMBER_LINES, ...project.MEMBER_LINES };

describe("whereZ", () => {
  const { records, cases } = vectors.read(
    "mqttBrokers",
    mqtt.broker.brokerZ,
    mqtt.broker.whereZ,
  );

  it.each(cases)("should parse the where of $name", ({ where }) => {
    expect(mqtt.broker.whereZ.safeParse(where).success).toBe(true);
  });

  it.each(cases.filter(({ serverComputed }) => serverComputed !== true))(
    "should match the records of $name",
    ({ where, expected }) => {
      const parsed = mqtt.broker.whereZ.parse(where);
      const matched = records
        .filter(([, record]) => mqtt.broker.matches(LINES, record, parsed))
        .map(([alias]) => alias);
      expect(matched.sort()).toEqual([...expected].sort());
    },
  );

  it("should mark a where with a regex as server-computed", () => {
    expect(mqtt.broker.serverComputed(LINES, { name: { regex: "^B" } })).toBe(true);
    expect(mqtt.broker.serverComputed(LINES, { name: { eq: "B" } })).toBe(false);
  });

  it("should reject a where on a field the filter does not have", () => {
    expect(mqtt.broker.whereZ.safeParse({ host: { eq: "x" } }).success).toBe(false);
  });
});

const record = (key: string, name: string): mqtt.broker.Broker =>
  mqtt.broker.brokerZ.parse({
    key,
    rack: 1,
    name,
    address: { host: "mqtt.example.com" },
  });

describeCompareCursors(mqtt.broker, record);
