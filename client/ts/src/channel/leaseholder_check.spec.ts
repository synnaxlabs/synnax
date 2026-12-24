// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { type channel } from "@/channel";
import { createTestClient, waitForCacheCurrent } from "@/testutil";

const FREE = 4095;

describe("Check: the leaseholder of a channel that another client creates", () => {
  it.each<[string, Partial<channel.New>]>([
    ["stored", {}],
    ["virtual", { virtual: true }],
    ["free", { virtual: true, leaseholder: FREE }],
  ])("should be the one that the Core gives a %s channel", async (_, props) => {
    const reader = createTestClient();
    await reader.connect();
    await waitForCacheCurrent(reader);
    const created = await createTestClient().channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      ...props,
    });
    // Only the stream brings the channel to the reader, which never retrieves it.
    await expect
      .poll(() => reader.channels.store.get(created.key)?.name)
      .toEqual(created.name);
    expect(reader.channels.store.get(created.key)?.leaseholder).toEqual(
      created.leaseholder,
    );
  });
});
