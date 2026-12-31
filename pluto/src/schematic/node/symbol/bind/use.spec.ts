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
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Bind } from "@/schematic/node/symbol/bind";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil/Synnax";
import { symbolNode } from "@/vis/symbolNode/aether";

const client = createTestClient();

describe("Bind.use", () => {
  const renderBind = async (
    props: Omit<Bind.UseProps, "aetherKey">,
    values: Record<number, number> = {},
  ) => {
    const channels = TelemTest.createChannels(values);
    const wrapper = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: symbolNode.REGISTRY,
      telemFactories: [channels.factory],
      controlled: true,
    });
    const { result, rerender } = renderHook(
      () => Bind.use({ ...props, aetherKey: "symbol" }),
      { wrapper },
    );
    return { result, rerender, ...channels };
  };

  it("should follow the channel of each state, and keep a local value", async () => {
    const { result, sources } = await renderBind(
      {
        states: [
          { key: "active", source: { type: "channel", key: 1 } },
          { key: "level", source: { type: "local", value: 3 } },
        ],
      },
      { 1: 1 },
    );
    await waitFor(() =>
      expect(result.current.readings).toEqual(
        new Map([
          ["active", { value: 1, stale: false }],
          ["level", { value: 3 }],
        ]),
      ),
    );
    act(() => sources.get(1)?.setValue(0));
    await waitFor(() => expect(result.current.readings.get("active")?.value).toBe(0));
  });

  it("should keep its values on a render that changes none of them", async () => {
    const { result, rerender } = await renderBind({
      states: [{ key: "level", source: { type: "local", value: 3 } }],
    });
    const { readings, commanded } = result.current;
    rerender();
    expect(result.current.readings).toBe(readings);
    expect(result.current.commanded).toBe(commanded);
  });

  it("should write a command to its channel", async () => {
    const { result, sinks } = await renderBind({
      states: [],
      commands: [{ type: "channel", channel: 2 }],
    });
    await waitFor(() => expect(sinks.has(2)).toBe(true));
    act(() => result.current.set("2", 5));
    await waitFor(() => expect(sinks.get(2)?.values).toEqual([5]));
  });

  it.each(["state", "command"])("should report a deleted %s channel", async (kind) => {
    const { key } = await client.channels.create({
      name: `bind_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.channels.delete(key);
    const { result } = await renderBind(
      kind === "state"
        ? { states: [{ key: "active", source: { type: "channel", key } }] }
        : { states: [], commands: [{ type: "channel", channel: key }] },
    );
    await waitFor(() => expect(result.current.deleted).toEqual([key]));
  });
});
