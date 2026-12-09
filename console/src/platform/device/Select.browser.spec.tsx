// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, rack, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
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
import { createTestClientWithGrants, findDialogTrigger } from "@/testutil";

const devicePath = deep.path<{ config: { device: string } }>().config.device;

const client = createTestClient();

const DEVICE_ICON = <Icon.Device />;

interface TestDevice {
  key: string;
  name: string;
  rack: number;
  configured: boolean;
}

const CONFIGURED: TestDevice = {
  key: "configured",
  name: "Configured device",
  rack: 3,
  configured: true,
};

const UNCONFIGURED: TestDevice = {
  key: "unconfigured",
  name: "Unconfigured device",
  rack: 4,
  configured: false,
};

const DEVICES = [CONFIGURED, UNCONFIGURED];

const ListItem = (props: List.ItemRenderProps<string>): ReactElement | null => {
  const item = List.useItem<string, TestDevice>(props.itemKey);
  if (item == null) return null;
  return <Select.Item {...props}>{item.name}</Select.Item>;
};

/** Lists and reads the devices from memory. */
const createSource = (devices: TestDevice[]): Device.SelectSource => ({
  List: ({ resourceName = "device", ...rest }: Device.SelectListProps) => {
    const { data, getItem } = List.useStaticData<string, TestDevice>({ data: devices });
    return (
      <Select.Single<string, TestDevice | undefined>
        {...rest}
        resourceName={resourceName}
        data={data}
        getItem={getItem}
      >
        {({ key, ...p }) => <ListItem key={key} {...p} />}
      </Select.Single>
    );
  },
  retrieve: async (_, key) => {
    const dev = devices.find((d) => d.key === key);
    if (dev == null) throw new Error(`no device ${key}`);
    return { rack: dev.rack, configured: dev.configured };
  },
});

const SOURCE = createSource(DEVICES);

const CONNECT_RESOURCE = channel.TYPE_RESOURCE_ID;

interface RenderSelectOptions
  extends
    Omit<Device.SelectProps, "icon" | "source">,
    Partial<Pick<Device.SelectProps, "icon" | "source">> {
  /** The client that renders the form. The test client when absent. */
  as?: Synnax;
}

const renderSelect = async ({
  icon = DEVICE_ICON,
  source = SOURCE,
  as = client,
  ...props
}: RenderSelectOptions): ReturnType<typeof renderWithDeviceForm> =>
  await renderWithDeviceForm(
    <>
      <Device.Select icon={icon} source={source} {...props} />
      <RackProbe />
      <CreateGrantProbe resource={CONNECT_RESOURCE} />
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
    const onConfigure = vi.fn();
    await renderSelect({ onConfigure });
    await openAndClick(CONFIGURED.name);
    await waitFor(() =>
      expect(screen.getByText(`rack:${CONFIGURED.rack}`)).toBeTruthy(),
    );
    const trigger = await findDialogTrigger();
    expect(trigger.textContent).toContain(CONFIGURED.name);
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should run onChange with the key of the selected device", async () => {
    const onChange = vi.fn();
    await renderSelect({ onConfigure: vi.fn(), onChange });
    await openAndClick(CONFIGURED.name);
    await waitFor(() =>
      expect(onChange).toHaveBeenCalledWith(CONFIGURED.key, expect.anything()),
    );
  });

  it("should call onConfigure with the device key when an unconfigured device is selected", async () => {
    const onConfigure = vi.fn();
    await renderSelect({ onConfigure });
    await openAndClick(UNCONFIGURED.name);
    await waitFor(() => expect(onConfigure).toHaveBeenCalledWith(UNCONFIGURED.key));
  });

  it("should select the device its connect action resolves with", async () => {
    const open = vi.fn(async () => await Promise.resolve(CONFIGURED.key));
    await renderSelect({
      onConfigure: vi.fn(),
      connect: { title: "test hardware", open, resource: CONNECT_RESOURCE },
    });
    await openAndClick("Connect test hardware");
    await waitFor(() =>
      expect(screen.getByText(`rack:${CONFIGURED.rack}`)).toBeTruthy(),
    );
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(CONFIGURED.name));
  });

  it("should offer to connect when the client may create the connect resource", async () => {
    await renderSelect({
      onConfigure: vi.fn(),
      connect: { title: "test hardware", open: vi.fn(), resource: CONNECT_RESOURCE },
      as: await createTestClientWithGrants(client, { create: [CONNECT_RESOURCE] }),
    });
    fireEvent.click(await findDialogTrigger());
    expect(await screen.findByText("Connect test hardware")).toBeTruthy();
  });

  it("should not offer to connect when the client may not create the connect resource", async () => {
    await renderSelect({
      onConfigure: vi.fn(),
      source: createSource([]),
      connect: { title: "test hardware", open: vi.fn(), resource: CONNECT_RESOURCE },
      as: await createTestClientWithGrants(client, {
        create: [rack.TYPE_RESOURCE_ID],
      }),
    });
    await screen.findByText("create granted:false");
    fireEvent.click(await findDialogTrigger());
    await screen.findByText("No devices connected");
    expect(screen.queryByText("Connect test hardware")).toBeNull();
  });

  it("should show its icon in the trigger", async () => {
    await renderSelect({ icon: <Icon.Logo.Modbus />, onConfigure: vi.fn() });
    const trigger = await findDialogTrigger();
    expect(trigger.querySelector(".lyra-icon--logo-modbus")).not.toBeNull();
  });

  it("should hide its label and use the given trigger variant in a table cell", async () => {
    await renderSelect({
      onConfigure: vi.fn(),
      showLabel: false,
      showHelpText: false,
      variant: "shadow",
    });
    expect(document.querySelector(".lyra-input-label")).toBeNull();
    const trigger = await findDialogTrigger();
    expect(trigger.className).toContain("--shadow");
    await openAndClick(CONFIGURED.name);
    await waitFor(() =>
      expect(screen.getByText(`rack:${CONFIGURED.rack}`)).toBeTruthy(),
    );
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
    await renderSelect({ onConfigure, source: { List, retrieve } });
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

  it("should show the empty content when no devices exist", async () => {
    await renderSelect({ onConfigure: vi.fn(), source: createSource([]) });
    fireEvent.click(await findDialogTrigger());
    await screen.findByText("No devices connected");
  });
});
