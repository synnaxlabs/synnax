// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { type PropsWithChildren, Suspense } from "react";
import { describe, expect, it, vi } from "vitest";

import { LabJack } from "@/feature/labjack";
import { createAsyncSynnaxWrapper } from "@/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedLabJackDevices: true } };
});

const client = createTestClient();

describe("LabJack.Device.useView with typed devices", async () => {
  const rack = await client.racks.create({ name: uniqueName("labjack_rack") });
  let serial = rack.key * 10;
  const create = async (
    model: labjack.device.Model,
    identifier: string,
  ): Promise<labjack.device.Device> =>
    await client.labjack.devices.create({
      rack: rack.key,
      name: "Bench",
      serial: (serial += 1),
      connection: "LJM_ctUSB",
      model,
      identifier,
      ports: { model },
    });

  const renderView = async (key: string) => {
    const Synnax = await createAsyncSynnaxWrapper({ client });
    const wrapper = ({ children }: PropsWithChildren) => (
      <Synnax>
        <Suspense>{children}</Suspense>
      </Synnax>
    );
    return await act(async () =>
      renderHook(() => LabJack.Device.useView({ key }), { wrapper }),
    );
  };

  it("should read a typed device with an identifier as configured", async () => {
    const dev = await create("t7", "bench");
    const { result } = await renderView(dev.key);
    await waitFor(() =>
      expect(result.current).toEqual({
        key: dev.key,
        rack: rack.key,
        name: "Bench",
        model: LabJack.Device.T7_MODEL,
        identifier: "bench",
        configured: true,
      }),
    );
  });

  it("should read a typed device without an identifier as not configured", async () => {
    const dev = await create("t7", "");
    const { result } = await renderView(dev.key);
    await waitFor(() => expect(result.current?.configured).toBe(false));
  });

  it("should map the T4 and T8 models to the task models", async () => {
    const t4 = await create("t4", "bench_t4");
    const t8 = await create("t8", "bench_t8");
    const { result: r4 } = await renderView(t4.key);
    const { result: r8 } = await renderView(t8.key);
    await waitFor(() => expect(r4.current?.model).toBe(LabJack.Device.T4_MODEL));
    await waitFor(() => expect(r8.current?.model).toBe(LabJack.Device.T8_MODEL));
  });
});
