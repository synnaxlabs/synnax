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

import { group } from "@/group";
import { createTestClient } from "@/testutil";

const remote = createTestClient();

describe("channel paths after a trim", () => {
  it("should keep the folders on the path of a watched channel", async () => {
    const outer = await remote.groups.create({ name: id.create(), scope: "channel" });
    const inner = await remote.groups.create({
      name: id.create(),
      parent: group.resourceID(outer.key),
    });
    const other = await remote.groups.create({ name: id.create(), scope: "channel" });
    const ch = await remote.channels.create({
      name: `path_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
      group: inner.key,
    });
    const client = createTestClient();
    onTestFinished(async () => await client.close());
    const live = client.channels.watch({
      where: { key: { in: [ch.key] } },
      includePath: true,
    });
    onTestFinished(live.onChange(() => {}));
    const { records } = await live.retrieve();
    expect(records[0].path).toEqual(`${outer.name}.${inner.name}.${ch.name}`);
    await client.groups.retrieve({ key: other.key });
    // A trim spares each record read since the last one, so the second trim is the one
    // that drops.
    client.groups.store.trim(0);
    client.groups.store.trim(0);
    expect(client.groups.store.has(other.key)).toBe(false);
    expect(client.groups.getCachedPath(inner.key)).toEqual([outer.name, inner.name]);
  });
});
