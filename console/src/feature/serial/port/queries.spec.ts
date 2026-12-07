// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Serial } from "@/feature/serial";
import { createPort, createPortRack } from "@/feature/serial/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Serial port queries", async () => {
  const rack = await createPortRack(client);

  describe("useRetrieve", () => {
    it("should retrieve the port with its status", async () => {
      const port = await createPort(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Serial.Port.useRetrieve({ key: port.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current.data?.name).toBe(port.name));
      expect(result.current.data?.status).toBeDefined();
    });
  });

  describe("useDelete", () => {
    it("should delete the port", async () => {
      const port = await createPort(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { result } = renderHook(() => Serial.Port.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(port.key);
      });
      await expect(
        client.serial.ports.retrieve({ where: { key: { eq: port.key } } }),
      ).resolves.toEqual([]);
    });
  });
});
