// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, device, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Device } from "@/platform/device";
import {
  CreateGrantProbe,
  createTestDevice,
  renderWithDeviceForm,
} from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { createTestClientWithGrants, findDialogTrigger } from "@/testutil";

const path = deep.path<{ rack: number }>();
const devicePath = deep.path<{ config: { device: string } }>().config.device;

const client = createTestClient();

const RackProbe = (): ReactElement => {
  const value = Form.useFieldValue(path.rack, { optional: true });
  return <div>{`rack:${value ?? "none"}`}</div>;
};
RackProbe.displayName = "RackProbe";

const DEVICE_ICON = <Icon.Device />;

interface RenderSelectOptions
  extends Omit<Device.SelectProps, "icon">, Partial<Pick<Device.SelectProps, "icon">> {
  /** The client that renders the form. The test client when absent. */
  as?: Synnax;
}

const renderSelect = async ({
  icon = DEVICE_ICON,
  as = client,
  ...props
}: RenderSelectOptions): ReturnType<typeof renderWithDeviceForm> =>
  await renderWithDeviceForm(
    <>
      <Device.Select icon={icon} {...props} />
      <RackProbe />
      <CreateGrantProbe resource={props.connect?.resource ?? device.TYPE_RESOURCE_ID} />
      <Modals.Stack />
    </>,
    { deviceKey: "", client: as },
  );

const openAndClick = async (name: string): Promise<void> => {
  fireEvent.click(await findDialogTrigger());
  fireEvent.click(await screen.findByText(name));
};

describe("Device.Select", () => {
  it("should write the selected device's rack into the form and skip onConfigure for a configured device", async () => {
    const make = uniqueName("make");
    const dev = await createTestDevice(client, { make, configured: true });
    const onConfigure = vi.fn();
    await renderSelect({ make, onConfigure });
    await openAndClick(dev.name);
    await waitFor(() => expect(screen.getByText(`rack:${dev.rack}`)).toBeTruthy());
    const trigger = await findDialogTrigger();
    expect(trigger.textContent).toContain(dev.name);
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should run onChange with the key of the selected device", async () => {
    const make = uniqueName("make");
    const dev = await createTestDevice(client, { make, configured: true });
    const onChange = vi.fn();
    await renderSelect({ make, onConfigure: vi.fn(), onChange });
    await openAndClick(dev.name);
    await waitFor(() =>
      expect(onChange).toHaveBeenCalledWith(dev.key, expect.anything()),
    );
  });

  it("should call onConfigure with the device key when an unconfigured device is selected", async () => {
    const make = uniqueName("make");
    const dev = await createTestDevice(client, { make, configured: false });
    const onConfigure = vi.fn();
    await renderSelect({ make, onConfigure });
    await openAndClick(dev.name);
    await waitFor(() => expect(onConfigure).toHaveBeenCalledWith(dev.key));
  });

  it("should only list devices matching the given make and model", async () => {
    const make = uniqueName("make");
    const matching = await createTestDevice(client, { make, model: "m1" });
    const other = await createTestDevice(client, { make, model: "m2" });
    await renderSelect({ make, model: "m1", onConfigure: vi.fn() });
    fireEvent.click(await findDialogTrigger());
    await screen.findByText(matching.name);
    expect(screen.queryByText(other.name)).toBeNull();
  });

  it("should intersect the base make filter with a custom filter prop", async () => {
    const make = uniqueName("make");
    const excluded = await createTestDevice(client, { make });
    const included = await createTestDevice(client, { make });
    const filter = (d: device.Device): boolean => d.key === included.key;
    await renderSelect({ make, filter, onConfigure: vi.fn() });
    fireEvent.click(await findDialogTrigger());
    await screen.findByText(included.name);
    expect(screen.queryByText(excluded.name)).toBeNull();
  });

  it("should select the device its connect action resolves with", async () => {
    const make = uniqueName("make");
    const dev = await createTestDevice(client, { make });
    const open = vi.fn(async () => await Promise.resolve(dev.key));
    await renderSelect({
      make,
      onConfigure: vi.fn(),
      connect: { title: "test hardware", open },
    });
    await openAndClick("Connect test hardware");
    await waitFor(() => expect(screen.getByText(`rack:${dev.rack}`)).toBeTruthy());
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(dev.name));
  });

  it("should offer to connect when the client may create the connect resource", async () => {
    await renderSelect({
      make: uniqueName("make"),
      onConfigure: vi.fn(),
      connect: {
        title: "test hardware",
        open: vi.fn(),
        resource: channel.TYPE_RESOURCE_ID,
      },
      as: await createTestClientWithGrants(client, {
        create: [channel.TYPE_RESOURCE_ID],
      }),
    });
    fireEvent.click(await findDialogTrigger());
    expect(await screen.findByText("Connect test hardware")).toBeTruthy();
  });

  it("should not offer to connect when the client may not create the connect resource", async () => {
    await renderSelect({
      make: uniqueName("make"),
      onConfigure: vi.fn(),
      connect: {
        title: "test hardware",
        open: vi.fn(),
        resource: channel.TYPE_RESOURCE_ID,
      },
      as: await createTestClientWithGrants(client, {
        create: [device.TYPE_RESOURCE_ID],
      }),
    });
    await screen.findByText("create granted:false");
    fireEvent.click(await findDialogTrigger());
    await screen.findByText("No devices connected");
    expect(screen.queryByText("Connect test hardware")).toBeNull();
  });

  it("should show its icon in the trigger", async () => {
    await renderSelect({
      make: uniqueName("make"),
      icon: <Icon.Logo.Modbus />,
      onConfigure: vi.fn(),
    });
    const trigger = await findDialogTrigger();
    expect(trigger.querySelector(".lyra-icon--logo-modbus")).not.toBeNull();
  });

  it("should hide its label and use the given trigger variant in a table cell", async () => {
    const make = uniqueName("make");
    const dev = await createTestDevice(client, { make, configured: true });
    await renderSelect({
      make,
      onConfigure: vi.fn(),
      showLabel: false,
      showHelpText: false,
      variant: "shadow",
    });
    expect(document.querySelector(".lyra-input-label")).toBeNull();
    const trigger = await findDialogTrigger();
    expect(trigger.className).toContain("--shadow");
    await openAndClick(dev.name);
    await waitFor(() => expect(screen.getByText(`rack:${dev.rack}`)).toBeTruthy());
  });

  it("should keep the rack of the last selected device when an earlier read ends later", async () => {
    type Retrieve = Device.SelectSource["retrieve"];
    type Selected = Awaited<ReturnType<Retrieve>>;
    const pending = new Map<string, (selected: Selected) => void>();
    const List = ({ onChange }: Device.SelectListProps): ReactElement => (
      <>
        <button onClick={() => onChange("first", { clicked: "first" })}>
          pick first
        </button>
        <button onClick={() => onChange("second", { clicked: "second" })}>
          pick second
        </button>
      </>
    );
    const retrieve: Retrieve = async (_, key) =>
      await new Promise((resolve) => pending.set(key, resolve));
    const onConfigure = vi.fn();
    await renderSelect({
      make: uniqueName("make"),
      onConfigure,
      source: { List, retrieve },
    });
    fireEvent.click(await screen.findByText("pick first"));
    fireEvent.click(screen.getByText("pick second"));
    await waitFor(() => expect(pending.size).toBe(2));
    pending.get("second")?.({ rack: 2, configured: true });
    await screen.findByText("rack:2");
    pending.get("first")?.({ rack: 1, configured: false });
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(screen.getByText("rack:2")).toBeTruthy();
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should drop a read when the form's device changes outside the select", async () => {
    type Retrieve = Device.SelectSource["retrieve"];
    type Selected = Awaited<ReturnType<Retrieve>>;
    const pending = new Map<string, (selected: Selected) => void>();
    const List = ({ onChange }: Device.SelectListProps): ReactElement => (
      <button onClick={() => onChange("first", { clicked: "first" })}>
        pick first
      </button>
    );
    const SetDevice = (): ReactElement => {
      const { set } = Form.useContext();
      return <button onClick={() => set(devicePath, "second")}>set second</button>;
    };
    const retrieve: Retrieve = async (_, key) =>
      await new Promise((resolve) => pending.set(key, resolve));
    const onConfigure = vi.fn();
    await renderWithDeviceForm(
      <>
        <Device.Select
          icon={DEVICE_ICON}
          make={uniqueName("make")}
          onConfigure={onConfigure}
          source={{ List, retrieve }}
        />
        <SetDevice />
        <RackProbe />
      </>,
      { deviceKey: "", client },
    );
    fireEvent.click(await screen.findByText("pick first"));
    await waitFor(() => expect(pending.size).toBe(1));
    fireEvent.click(screen.getByText("set second"));
    pending.get("first")?.({ rack: 1, configured: false });
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(screen.queryByText("rack:1")).toBeNull();
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should show the empty content when no devices match the make", async () => {
    await renderSelect({ make: uniqueName("make"), onConfigure: vi.fn() });
    fireEvent.click(await findDialogTrigger());
    await screen.findByText("No devices connected");
  });
});
