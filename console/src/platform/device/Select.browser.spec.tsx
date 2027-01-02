// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, ni, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { deep } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { Device } from "@/platform/device";
import {
  CreateGrantProbe,
  RackProbe,
  renderWithDeviceForm,
} from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { createTestClientWithGrants } from "@/testutil";

const devicePath = deep.path<{ config: { device: string } }>().config.device;

const client = createTestClient();

const DEVICE_ICON = <Icon.Device />;

interface Entry {
  key: string;
  name: string;
  rack: number;
  configured: boolean;
}

/**
 * Lists the entries as buttons, with the empty content, footer, icon, and trigger
 * variant that the select gives its list.
 */
const createSource = (entries: Entry[] = []): Device.SelectSource => ({
  typeName: "Modbus server",
  List: ({ onChange, emptyContent, footer, icon, triggerProps, value }) => (
    <>
      {entries.map((e) => (
        <button key={e.key} onClick={() => onChange(e.key, { clicked: e.key })}>
          {e.name}
        </button>
      ))}
      {entries.length === 0 && <span>{emptyContent}</span>}
      {footer}
      {icon}
      <span>{`variant:${triggerProps?.variant ?? "none"}`}</span>
      <span>{`value:${value ?? "none"}`}</span>
    </>
  ),
  resourceID: ni.device.resourceID,
  retrieve: async (_, key) => {
    const entry = entries.find((e) => e.key === key);
    if (entry == null) throw new Error(`no entry ${key}`);
    return entry;
  },
});

const FIRST: Entry = { key: "first", name: "First", rack: 7, configured: true };
const UNCONFIGURED: Entry = {
  key: "second",
  name: "Second",
  rack: 8,
  configured: false,
};

interface RenderSelectOptions
  extends
    Omit<Device.SelectProps, "icon" | "source">,
    Partial<Pick<Device.SelectProps, "icon" | "source">> {
  /** The client that renders the form. The test client when absent. */
  as?: Synnax;
}

const renderSelect = async ({
  icon = DEVICE_ICON,
  source = createSource([FIRST, UNCONFIGURED]),
  as = client,
  ...props
}: RenderSelectOptions): ReturnType<typeof renderWithDeviceForm> =>
  await renderWithDeviceForm(
    <>
      <Device.Select icon={icon} source={source} {...props} />
      <RackProbe />
      <CreateGrantProbe
        resource={props.connect?.resource ?? Device.SCOPE_RESOURCE_ID}
      />
      <Modals.Stack />
    </>,
    { deviceKey: "", client: as },
  );

describe("Device.Select", () => {
  it("should write the selected device's rack into the form and skip onConfigure for a configured device", async () => {
    const onConfigure = vi.fn();
    await renderSelect({ onConfigure });
    fireEvent.click(await screen.findByText(FIRST.name));
    await screen.findByText(`rack:${FIRST.rack}`);
    expect(screen.getByText(`value:${FIRST.key}`)).toBeTruthy();
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should run onChange with the key of the selected device", async () => {
    const onChange = vi.fn();
    await renderSelect({ onConfigure: vi.fn(), onChange });
    fireEvent.click(await screen.findByText(FIRST.name));
    await waitFor(() =>
      expect(onChange).toHaveBeenCalledWith(FIRST.key, expect.anything()),
    );
  });

  it("should call onConfigure with the device key when an unconfigured device is selected", async () => {
    const onConfigure = vi.fn();
    await renderSelect({ onConfigure });
    fireEvent.click(await screen.findByText(UNCONFIGURED.name));
    await waitFor(() => expect(onConfigure).toHaveBeenCalledWith(UNCONFIGURED.key));
  });

  it("should select the device its connect action resolves with", async () => {
    const open = vi.fn(async () => await Promise.resolve(FIRST.key));
    await renderSelect({
      onConfigure: vi.fn(),
      connect: { title: "test hardware", open },
    });
    fireEvent.click(await screen.findByText("Connect test hardware"));
    await screen.findByText(`rack:${FIRST.rack}`);
    expect(screen.getByText(`value:${FIRST.key}`)).toBeTruthy();
  });

  it("should offer to connect when the client may create the connect resource", async () => {
    await renderSelect({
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
    expect(await screen.findByText("Connect test hardware")).toBeTruthy();
  });

  it("should not offer to connect when the client may not create the connect resource", async () => {
    await renderSelect({
      onConfigure: vi.fn(),
      connect: {
        title: "test hardware",
        open: vi.fn(),
        resource: channel.TYPE_RESOURCE_ID,
      },
      as: await createTestClientWithGrants(client, {
        create: [Device.SCOPE_RESOURCE_ID],
      }),
    });
    await screen.findByText("create granted:false");
    expect(screen.queryByText("Connect test hardware")).toBeNull();
  });

  it("should give its icon to the list", async () => {
    const { container } = await renderSelect({
      icon: <Icon.Logo.Modbus />,
      onConfigure: vi.fn(),
    });
    await screen.findByText(FIRST.name);
    expect(container.querySelector(".lyra-icon--logo-modbus")).not.toBeNull();
  });

  it("should hide its label and give the trigger variant to the list", async () => {
    await renderSelect({
      onConfigure: vi.fn(),
      showLabel: false,
      showHelpText: false,
      variant: "shadow",
    });
    await screen.findByText("variant:shadow");
    expect(document.querySelector(".lyra-input-label")).toBeNull();
  });

  it("should give its empty content to the list", async () => {
    await renderSelect({ onConfigure: vi.fn(), source: createSource() });
    await screen.findByText("No devices connected");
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
      onConfigure,
      source: {
        typeName: "NI device",
        List,
        resourceID: ni.device.resourceID,
        retrieve,
      },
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
          onConfigure={onConfigure}
          source={{
            typeName: "NI device",
            List,
            resourceID: ni.device.resourceID,
            retrieve,
          }}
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
});
