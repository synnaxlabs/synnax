// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id, uuid } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { createAsyncSynnaxWrapper } from "@/testutil";
import { Readout } from "@/vis/readout";

const client = createTestClient();

const createChannel = async (dataType: DataType): Promise<number> => {
  const { key } = await client.channels.create({
    name: `kind_${id.create()}`,
    dataType,
    virtual: true,
  });
  return key;
};

describe("useKinds", () => {
  it("should give the kind of each readout in order", async () => {
    const number = await createChannel(DataType.FLOAT32);
    const text = await createChannel(DataType.STRING);
    const enumeration = uuid.create();
    const sources = [
      { channel: text },
      { channel: number },
      { channel: number, enumeration },
      { channel: text, enumeration },
      { channel: 0 },
    ];
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Readout.useKinds(sources), { wrapper });
    await waitFor(() =>
      expect(result.current).toEqual(["text", "number", "name", "text", "number"]),
    );
  });

  it("should give a number or a name to readouts without a channel", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () =>
        Readout.useKinds([{ channel: 0 }, { channel: 0, enumeration: uuid.create() }]),
      { wrapper },
    );
    expect(result.current).toEqual(["number", "name"]);
  });

  it("should give no kinds for no readouts", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Readout.useKinds([]), { wrapper });
    expect(result.current).toEqual([]);
  });
});
