// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { type CrudeDataType, id } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper } from "@/testutil";

describe("useHaulFilter", () => {
  const client = createTestClient();
  let number: channel.Channel;
  let video: channel.Channel;
  beforeAll(async () => {
    [number, video] = await client.channels.create(
      [DataType.FLOAT32, DataType.VIDEO].map((dataType) => ({
        name: id.create(),
        dataType,
        virtual: true,
      })),
    );
  });

  const renderFilter = async (excluded: CrudeDataType[] = [DataType.VIDEO]) => {
    const wrapper = await createAsyncSynnaxWrapper({ client });
    return renderHook(() => Channel.useHaulFilter(excluded), { wrapper }).result
      .current;
  };

  it("should leave out the channels of an excluded data type", async () => {
    const filter = await renderFilter();
    const items = [number, video].map(({ key }) => Channel.createHaulItem(key));
    expect(filter(items)).toEqual([items[0]]);
  });

  it("should take the name of an excluded data type", async () => {
    const filter = await renderFilter(["video"]);
    const items = [number, video].map(({ key }) => Channel.createHaulItem(key));
    expect(filter(items)).toEqual([items[0]]);
  });

  it("should leave out items that are not channels", async () => {
    const filter = await renderFilter();
    expect(filter([{ type: "range", key: "a" }])).toEqual([]);
  });

  it("should keep a channel that the cache does not hold", async () => {
    const filter = await renderFilter();
    const items = [Channel.createHaulItem(1)];
    expect(filter(items)).toEqual(items);
  });
});
