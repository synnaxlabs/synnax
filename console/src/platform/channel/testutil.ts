// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { onTestFinished } from "vitest";
import { page, server } from "vitest/browser";

/**
 * Sizes the page until the spec ends. The default page is narrower than a dialog, so a
 * dialog there is always as wide as the page and no growth shows.
 */
export const resizePage = async (width: number, height: number): Promise<void> => {
  const initial = server.config.browser.viewport;
  onTestFinished(async () => await page.viewport(initial.width, initial.height));
  await page.viewport(width, height);
};

/** Creates a real timestamp index channel on the connected Core. */
export const createTestIndexChannel = async (
  client: Synnax,
): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("idx"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
    leaseholder: 1,
  });

export interface TestIndexedPair {
  index: channel.Channel;
  data: channel.Channel;
}

/** Creates an index channel and a float64 data channel indexed by it. */
export const createTestIndexedPair = async (
  client: Synnax,
): Promise<TestIndexedPair> => {
  const index = await createTestIndexChannel(client);
  const data = await client.channels.create({
    name: uniqueName("data"),
    dataType: DataType.FLOAT64,
    index: index.key,
    leaseholder: 1,
  });
  return { index, data };
};

/** Creates a calculated channel that holds a constant. */
export const createTestCalculatedChannel = async (
  client: Synnax,
): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("calc"),
    dataType: DataType.FLOAT32,
    virtual: true,
    expression: "return 1",
  });
