// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";
import { Device } from "@/platform/device";
import {
  ADAPTER,
  createTestDevice,
  setTestDeviceStatus,
  TEST_DEVICE_STATUS_MESSAGE,
} from "@/platform/device/testutil";
import { Errors } from "@/platform/errors";
import { Modals } from "@/platform/modals";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import { getBySelector, renderWithConsole, resizePage } from "@/testutil";

const client = createTestClient();

const HINT = /A short prefix for every channel/;

const onCreateReadTask = vi.fn();
const onBack = vi.fn();

const HARDWARE: Device.Hardware = {
  key: "ni",
  name: "Acme",
  title: "Acme hardware",
  description: "",
  icon: <Icon.Hardware />,
  make: "acme",
  scanType: "acme_scan",
  location: { shape: "plain" },
  checks: [],
  Configure: Device.createConfigure({ icon: <Icon.Hardware />, adapter: ADAPTER }),
};

const Configure = Device.createConfigure({ icon: <Icon.Hardware />, adapter: ADAPTER });

const useConfigureWithActionsModal = Modals.create<Device.ConfigureModalParams>(
  ({ deviceKey, close }) => (
    <Configure
      deviceKey={deviceKey}
      close={close}
      onCreateReadTask={onCreateReadTask}
      onBack={onBack}
    />
  ),
);

const useConnectStepModal = Modals.create(() => <Device.ConnectFrame />);

const setup = async (
  useOpen: typeof Device.useConfigureModal = Device.useConfigureModal,
  analytics?: Analytics.Sink,
) => {
  const dev = await createTestDevice(client, {
    configured: false,
    name: uniqueName("my_sensor"),
  });
  const handle = await renderModalOpener(
    useOpen,
    [{ deviceKey: dev.key, hardware: HARDWARE }],
    {
      client,
      analytics,
    },
  );
  await waitFor(() => expect(nameInput().value).toEqual(dev.name));
  return { dev, ...handle };
};

const nameInput = (): HTMLInputElement =>
  screen.getByRole<HTMLInputElement>("textbox", { name: /^Name/ });
const identifierInput = (): HTMLInputElement =>
  screen.getByRole<HTMLInputElement>("textbox", { name: /^Identifier/ });

const save = async (label = "Save") => {
  await act(async () => {
    fireEvent.click(findButton(label));
  });
};

describe("device Configure", () => {
  beforeEach(() => {
    onCreateReadTask.mockClear();
    onBack.mockClear();
  });

  it("should not render the form while the device has not been retrieved", async () => {
    await renderWithConsole(
      <Errors.SuspenseBoundary>
        <Configure deviceKey={id.create()} close={vi.fn()} />
      </Errors.SuspenseBoundary>,
      { onCaughtError: () => {} },
    );
    expect(screen.queryByText(HINT)).toBeNull();
  });

  it("should leave the device unconfigured when the name is cleared", async () => {
    const { dev } = await setup();
    fireEvent.change(nameInput(), { target: { value: "" } });
    fireEvent.change(identifierInput(), { target: { value: "sensor_1" } });
    await save();
    expect(screen.getByText(HINT)).toBeTruthy();
    const unchanged = await client.ni.devices.retrieve(dev.key);
    expect(unchanged.identifier).toBeUndefined();
  });

  it("should keep a space at an end while a person types and save without it", async () => {
    const { dev } = await setup();
    const name = uniqueName("renamed");
    fireEvent.change(nameInput(), { target: { value: ` ${name} ` } });
    expect(nameInput().value).toBe(` ${name} `);
    fireEvent.change(identifierInput(), { target: { value: "sensor_1" } });
    await save();
    await waitFor(async () => {
      const saved = await client.ni.devices.retrieve(dev.key);
      expect(saved.name).toBe(name);
      expect(saved.identifier).toBe("sensor_1");
    });
  });

  it("should leave the device unconfigured when the identifier is invalid", async () => {
    const { dev } = await setup();
    fireEvent.change(identifierInput(), { target: { value: "1x" } });
    await save();
    expect(screen.getByText(HINT)).toBeTruthy();
    const unchanged = await client.ni.devices.retrieve(dev.key);
    expect(unchanged.identifier).toBeUndefined();
  });

  it("should keep the status that the Driver reported on a rename", async () => {
    const { dev } = await setup();
    await setTestDeviceStatus(client, dev);
    const newName = uniqueName("renamed_sensor");
    fireEvent.change(nameInput(), { target: { value: newName } });
    fireEvent.change(identifierInput(), { target: { value: "sensor_1" } });
    await save();
    await waitFor(async () => {
      const { status } = await client.ni.devices.retrieve({
        key: dev.key,
        includeStatus: true,
      });
      expect(status).toMatchObject({
        name: newName,
        message: TEST_DEVICE_STATUS_MESSAGE,
      });
    });
  });

  it("should configure the device with the edited name and identifier, then close", async () => {
    const { dev } = await setup();
    const newName = uniqueName("renamed_sensor");
    fireEvent.change(nameInput(), { target: { value: newName } });
    fireEvent.change(identifierInput(), { target: { value: "sensor_1" } });
    await save();
    await waitFor(async () => {
      const updated = await client.ni.devices.retrieve(dev.key);
      expect(updated.name).toEqual(newName);
      expect(updated.identifier).toEqual("sensor_1");
    });
    await waitFor(() => expect(screen.queryByText(HINT)).toBeNull());
  });

  it("should show the location of the device", async () => {
    await setup();
    expect(screen.getByText("dev1")).toBeTruthy();
  });

  it("should fill the identifier from a suggestion for the name the user entered", async () => {
    await setup();
    fireEvent.change(nameInput(), { target: { value: "bench sensor" } });
    fireEvent.click(findButton("bench"));
    expect(identifierInput().value).toEqual("bench");
  });

  it("should report the make of the device it configured", async () => {
    const analytics = createTestSink();
    await setup(Device.useConfigureModal, analytics);
    fireEvent.change(identifierInput(), { target: { value: "sensor_1" } });
    await save();
    await waitFor(() =>
      expect(analytics.capture).toHaveBeenCalledWith("device_configured", {
        make: "acme",
      }),
    );
  });

  describe("actions", () => {
    it("should not offer a read task or Back without their handlers", async () => {
      await setup();
      expect(findButton("Save")).toBeTruthy();
      expect(screen.queryByText("Save and create read task")).toBeNull();
      expect(screen.queryByText("Back")).toBeNull();
    });

    it("should create a read task for the device only after it saves", async () => {
      const { dev } = await setup(useConfigureWithActionsModal);
      fireEvent.change(identifierInput(), { target: { value: "sensor_1" } });
      await save("Save and create read task");
      await waitFor(() => expect(onCreateReadTask).toHaveBeenCalledWith(dev.key));
      const updated = await client.ni.devices.retrieve(dev.key);
      expect(updated.identifier).toEqual("sensor_1");
    });

    it("should not create a read task when the save is rejected", async () => {
      await setup(useConfigureWithActionsModal);
      fireEvent.change(identifierInput(), { target: { value: "1x" } });
      await save("Save and create read task");
      expect(screen.getByText(HINT)).toBeTruthy();
      expect(onCreateReadTask).not.toHaveBeenCalled();
    });

    it("should hold Back while the device saves", async () => {
      await setup(useConfigureWithActionsModal);
      fireEvent.change(identifierInput(), { target: { value: "sensor_1" } });
      fireEvent.click(findButton("Save"));
      fireEvent.click(findButton("Back"));
      expect(onBack).not.toHaveBeenCalled();
      await waitFor(() => expect(screen.queryByText(HINT)).toBeNull());
    });

    it("should be as wide as the other steps of the connect flow", async () => {
      await resizePage(1280, 800);
      const getWidth = (): number =>
        getBySelector<HTMLElement>(screen.getByRole("dialog"), ".lyra-dialog__dialog")
          .offsetWidth;
      const { unmount } = await renderModalOpener(useConnectStepModal, []);
      const step = getWidth();
      unmount();
      await setup(useConfigureWithActionsModal);
      expect(getWidth()).toBe(step);
    });

    it("should go back without saving", async () => {
      const { dev } = await setup(useConfigureWithActionsModal);
      fireEvent.change(identifierInput(), { target: { value: "sensor_1" } });
      fireEvent.click(findButton("Back"));
      expect(onBack).toHaveBeenCalledOnce();
      const unchanged = await client.ni.devices.retrieve(dev.key);
      expect(unchanged.identifier).toBeUndefined();
    });
  });
});
