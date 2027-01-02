// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { Device } from "@/platform/device";
import {
  ADAPTER,
  createTestDevice,
  type CreateTestDeviceOptions,
  renderListener,
  setTestDeviceStatus,
} from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { Notifications } from "@/platform/notifications";
import { createConsoleWrapper, installPortalRoot } from "@/testutil";

const client = createTestClient();
// Writes devices as the Driver does, so the client under test receives them from the
// change stream.
const driver = createTestClient();

const { useListenForChanges, Notification } = Device.createFoundNotifications({
  hardware: {
    key: "ni",
    name: "Test",
    title: "Test hardware",
    description: "",
    icon: <Icon.Device />,
    make: "acme",
    scanType: "test_scan",
    location: { shape: "plain" },
    checks: [],
    Configure: Device.createConfigure({ icon: <Icon.Device />, adapter: ADAPTER }),
  },
  adapter: { ...ADAPTER, replaceNote: "The tasks stop first." },
  detailsKey: "unconfiguredTestDevice",
  message: (model) => `${model} connected`,
  onAdded: (c, handler) =>
    c.ni.devices.onSet((d, origin, added) => {
      if (origin !== "stream" || !added) return;
      handler({ ...d, configured: d.identifier != null });
    }),
});

const createConnected = async (
  options: CreateTestDeviceOptions,
): Promise<ni.device.Device> => {
  const device = await createTestDevice(driver, options);
  await setTestDeviceStatus(driver, device);
  return device;
};

describe("useListenForChanges", () => {
  const named =
    ({ name }: ni.device.Device) =>
    (s: Status.NotificationSpec): boolean =>
      s.name === name;

  it("should notify once for a new device, and not for a configured one", async () => {
    const { statuses } = await renderListener(
      useListenForChanges,
      ADAPTER.useFound,
      createTestClient(),
    );
    const configured = await createTestDevice(driver);
    const old = await createTestDevice(driver);
    const device = await createConnected({ configured: false, rack: old.rack });
    const last = await createTestDevice(driver, { configured: false });
    await waitFor(() => expect(statuses().filter(named(last))).toHaveLength(1));
    expect(
      statuses()
        .filter(named(device))
        .map((s) => [s.message, s.count]),
    ).toEqual([["model connected", 1]]);
    expect(statuses().filter(named(configured))).toEqual([]);
  });

  it("should notify for a device that could replace one before the session", async () => {
    const old = await createTestDevice(driver);
    const device = await createConnected({ configured: false, rack: old.rack });
    const alone = await createConnected({ configured: false });
    const other = await createConnected({
      configured: false,
      rack: old.rack,
      model: "other",
    });
    const { statuses } = await renderListener(
      useListenForChanges,
      ADAPTER.useFound,
      createTestClient(),
    );
    await waitFor(() => expect(statuses().filter(named(device))).toHaveLength(1));
    expect(statuses().filter(named(alone))).toEqual([]);
    expect(statuses().filter(named(other))).toEqual([]);
  });
});

describe("Notification", () => {
  installPortalRoot();

  const Harness = ({ deviceKey }: { deviceKey: string }): ReactElement => {
    const add = Status.useAdder();
    return (
      <>
        <button
          onClick={() =>
            add<z.ZodUnknown>({
              variant: "info",
              message: "model connected",
              details: { unconfiguredTestDevice: deviceKey },
            })
          }
        >
          add
        </button>
        <Notifications.Feed notifications={[Notification]} />
        <Modals.Stack />
      </>
    );
  };

  const findNotice = async (deviceKey: string): Promise<HTMLElement> => {
    const { wrapper } = await createConsoleWrapper({ client });
    render(<Harness deviceKey={deviceKey} />, { wrapper });
    fireEvent.click(screen.getByText("add"));
    const text = await screen.findByText("model connected");
    const notice = text.closest<HTMLElement>("[role='status']");
    if (notice == null) throw new Error("no notice for the device");
    return notice;
  };

  const findButtons = async (notice: HTMLElement, count: number): Promise<string[]> =>
    await waitFor(() => {
      const names = within(notice)
        .getAllByRole("button")
        .map((b) => (b.textContent ?? "").trim())
        .filter((t) => t !== "");
      expect(names).toHaveLength(count);
      return names;
    });

  it("should replace the old device in one click", async () => {
    const old = await createTestDevice(driver);
    const device = await createConnected({ configured: false, rack: old.rack });
    const notice = await findNotice(device.key);
    await within(notice).findByText(
      `Does it replace ${old.name}? The tasks stop first.`,
    );
    fireEvent.click(within(notice).getByText(`Replace ${old.name}`));
    await screen.findByText("Replaced device");
    expect(screen.queryByText("model connected")).toBeNull();
    const { resourceName } = await driver.ni.devices.retrieve(old.key);
    expect(resourceName).toEqual(device.resourceName);
    await expect(driver.ni.devices.retrieve(device.key)).rejects.toThrow(NotFoundError);
  });

  it("should name each old device in order, and drop one that connects again", async () => {
    const prefix = uniqueName("daq");
    const b = await createTestDevice(driver, { name: `${prefix}-10` });
    const a = await createTestDevice(driver, { name: `${prefix}-9`, rack: b.rack });
    const device = await createConnected({ configured: false, rack: a.rack });
    const notice = await findNotice(device.key);
    await within(notice).findByText(/^Does it replace one of your devices\?/);
    expect(await findButtons(notice, 3)).toEqual([
      `Replace ${a.name}`,
      `Replace ${b.name}`,
      "Configure",
    ]);
    await setTestDeviceStatus(driver, a);
    expect(await findButtons(notice, 2)).toEqual([`Replace ${b.name}`, "Configure"]);
  });

  it("should offer only the old devices that are configured and fit", async () => {
    const old = await createTestDevice(driver);
    await createTestDevice(driver, { rack: old.rack, configured: false });
    await createTestDevice(driver);
    const device = await createConnected({ configured: false, rack: old.rack });
    const notice = await findNotice(device.key);
    await within(notice).findByText(/^Does it replace/);
    expect(await findButtons(notice, 2)).toEqual([`Replace ${old.name}`, "Configure"]);
  });

  it("should ask nothing while the new device is disconnected", async () => {
    const old = await createTestDevice(driver);
    const device = await createConnected({ configured: false, rack: old.rack });
    const notice = await findNotice(device.key);
    await findButtons(notice, 2);
    await setTestDeviceStatus(driver, device, false);
    expect(await findButtons(notice, 1)).toEqual(["Configure"]);
    await setTestDeviceStatus(driver, device);
    expect(await findButtons(notice, 2)).toEqual([`Replace ${old.name}`, "Configure"]);
  });

  it("should stop asking once the user configures the new device", async () => {
    const old = await createTestDevice(driver);
    const device = await createConnected({ configured: false, rack: old.rack });
    const notice = await findNotice(device.key);
    await findButtons(notice, 2);
    await driver.ni.devices.dispatch(
      device.key,
      ni.device.set({ path: ["identifier"], value: "new_id" }),
    );
    expect(await findButtons(notice, 1)).toEqual(["Configure"]);
  });

  it("should offer nothing once the new device is gone", async () => {
    const device = await createConnected({ configured: false });
    const notice = await findNotice(device.key);
    await within(notice).findByText("Configure");
    await driver.ni.devices.delete(device.key);
    await waitFor(() => expect(within(notice).queryByText("Configure")).toBeNull());
  });

  it("should open the configure form from Configure", async () => {
    const device = await createConnected({ configured: false });
    const notice = await findNotice(device.key);
    const configure = await within(notice).findByText("Configure");
    // The form suspends on its retrieve, so it must mount inside an async act.
    await act(async () => fireEvent.click(configure));
    expect(await screen.findByDisplayValue(device.name)).toBeTruthy();
  });
});
