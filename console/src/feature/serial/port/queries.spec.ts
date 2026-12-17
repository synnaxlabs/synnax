// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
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
      expect(result.current.data?.status).toMatchObject({
        variant: "info",
        message: "Waiting for the Driver",
        details: { port: port.key, connected: false },
      });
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

  describe("useForm", () => {
    it("should keep one key across a retried create", async () => {
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("serial_port");
      const missingRack = 4_000_000;
      const { result } = renderHook(
        () =>
          Serial.Port.useForm({
            query: null,
            initialValues: {
              ...Serial.Port.INITIAL_VALUES,
              name,
              path: "/dev/ttyUSB0",
              rack: missingRack,
            },
          }),
        { wrapper },
      );
      const { formPath } = Serial.Port;
      expect(await act(async () => await result.current.saveAsync())).toBe(false);
      const key = result.current.form.get(formPath.key).value;
      expect(key).not.toBe("");
      act(() => result.current.form.set(formPath.rack, rack.key));
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      expect(result.current.form.get(formPath.key).value).toBe(key);
      const ports = await client.serial.ports.retrieve({
        where: { name: { eq: name } },
      });
      expect(ports.map((p) => p.key)).toEqual([key]);
    });

    it("should update a port whose create committed before a lost reply", async () => {
      const port = await createPort(client, rack.key);
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const name = uniqueName("renamed");
      const { result } = renderHook(
        () =>
          Serial.Port.useForm({
            query: null,
            initialValues: { ...Serial.Port.formSchema.parse(port), name },
          }),
        { wrapper },
      );
      expect(await act(async () => await result.current.saveAsync())).toBe(true);
      const stored = await client.serial.ports.retrieve({ key: port.key });
      expect(stored.name).toBe(name);
    });
  });
});
