// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Flux } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";

import {
  createTestDevice,
  renderWithDeviceForm,
  useTestDeviceResult,
} from "@/platform/device/testutil";
import { ICD } from "@/platform/icd";
import { renderHookWithConsole } from "@/testutil";

const client = createTestClient();

const createICD = async () =>
  await client.icds.create({ name: uniqueName("icd"), messages: [] });

describe("useRedeployTooltip", () => {
  const renderTooltip = async (keys: icd.Key[], device?: ICD.RedeployDevice) =>
    await renderHookWithConsole(() => ICD.useRedeployTooltip(keys, device), { client });

  it("should name an ICD that the task uses twice once", async () => {
    const ic = await createICD();
    const { result } = await renderTooltip([ic.key, ic.key]);
    await waitFor(() =>
      expect(result.current).toBe(
        `This task or the ICD ${ic.name} changed since deploy. Redeploy to apply.`,
      ),
    );
  });

  it("should name each ICD that the task uses, in the order of the task", async () => {
    const first = await createICD();
    const second = await createICD();
    const { result } = await renderTooltip([second.key, first.key]);
    await waitFor(() =>
      expect(result.current).toBe(
        `This task or the ICDs ${second.name} and ${first.name} changed since deploy. Redeploy to apply.`,
      ),
    );
  });

  it("should name the device of a task that uses no ICD", async () => {
    const { result } = await renderTooltip([], { noun: "bus", name: "Engine CAN" });
    expect(result.current).toBe(
      "This task or the bus Engine CAN changed since deploy. Redeploy to apply.",
    );
  });

  it("should name the device before the ICDs", async () => {
    const first = await createICD();
    const second = await createICD();
    const device = { noun: "bus", name: "Engine CAN" };
    const one = await renderTooltip([first.key], device);
    await waitFor(() =>
      expect(one.result.current).toBe(
        `This task, the bus Engine CAN, or the ICD ${first.name} changed since deploy. Redeploy to apply.`,
      ),
    );
    const two = await renderTooltip([first.key, second.key], device);
    await waitFor(() =>
      expect(two.result.current).toBe(
        `This task, the bus Engine CAN, or the ICDs ${first.name} and ${second.name} changed since deploy. Redeploy to apply.`,
      ),
    );
  });

  it("should return nothing for a task with no device and no ICD", async () => {
    const { result } = await renderTooltip([]);
    expect(result.current).toBeUndefined();
  });
});

describe("createUseRedeployDevice", () => {
  const useRedeployDevice = ICD.createUseRedeployDevice("bus", useTestDeviceResult);

  /** Shows the tooltip of a task that uses the ICDs of keys, or "default". */
  const Tooltip = ({ keys = [] }: { keys?: icd.Key[] }) => {
    const device = useRedeployDevice();
    return ICD.useRedeployTooltip(keys, device) ?? "default";
  };

  it("should leave the device out while the task has none", async () => {
    const { key, name } = await createICD();
    await renderWithDeviceForm(createElement(Tooltip, { keys: [key] }), {
      deviceKey: "",
      client,
    });
    await screen.findByText(
      `This task or the ICD ${name} changed since deploy. Redeploy to apply.`,
    );
  });

  it("should fall back to the default tooltip once the device is deleted", async () => {
    const { key } = await createICD();
    const dev = await createTestDevice(client);
    await renderWithDeviceForm(createElement(Tooltip, { keys: [key] }), {
      deviceKey: dev.key,
      client,
    });
    await screen.findByText(new RegExp(`the bus ${dev.name}, or the ICD`));
    await client.ni.devices.delete(dev.key);
    await screen.findByText("default");
  });

  it.each([
    { device: "a device", create: async () => (await createTestDevice(client)).key },
    { device: "a missing device", create: async () => uuid.create() },
  ])("should retrieve $device once across renders", async ({ create }) => {
    const retrieve = vi.fn(
      async ({ client: c, query }: Flux.RetrieveParams<{ key: string }>) =>
        await c.ni.devices.retrieve(query),
    );
    const { useResult } = Flux.createRetrieve({ name: "Counted device", retrieve });
    const useDevice = ICD.createUseRedeployDevice("bus", useResult);
    const Renders = () => {
      const [renders, setRenders] = useState(0);
      useDevice();
      return createElement(
        "button",
        { onClick: () => setRenders(renders + 1) },
        renders,
      );
    };
    await renderWithDeviceForm(createElement(Renders), {
      deviceKey: await create(),
      client,
    });
    await waitFor(() => expect(retrieve).toHaveBeenCalled());
    await act(async () => {
      await Promise.allSettled(retrieve.mock.results.map(({ value }) => value));
    });
    fireEvent.click(screen.getByRole("button", { name: "0" }));
    await act(async () => {
      fireEvent.click(await screen.findByRole("button", { name: "1" }));
    });
    await screen.findByRole("button", { name: "2" });
    expect(retrieve).toHaveBeenCalledTimes(1);
  });
});
