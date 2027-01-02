// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";
import { expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { type ReactElement, Suspense, use } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { ContextMenu } from "@/platform/context-menu";
import { Device } from "@/platform/device";
import {
  createTestDevice,
  renderWithDeviceForm,
  useTestDeviceResult,
} from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { findLastEnabledButton } from "@/platform/modals/testutil";
import { Tree } from "@/platform/tree";
import {
  awaitTextEditingElement,
  awaitTextEditingExit,
  commitTextEdit,
  createTestClientWithGrants,
  findDialogTriggerByText,
  searchList,
  SHORTCUT_OS,
} from "@/testutil";

const client = createTestClient();

const { useUpdate: useDelete } = Flux.createUpdate<string | string[]>({
  name: "Spec device",
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.ni.devices.delete(data);
    return data;
  },
});

const { useUpdate: useRename } = Flux.createUpdate<{ key: string; name: string }>({
  name: "Spec device",
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    await client.ni.devices.rename(data.key, data.name);
    return data;
  },
});

const ITEMS: Tree.Items = {
  ni_device: Device.createStatusTreeItem({
    typeName: "Spec device",
    icon: <Icon.Device />,
    resourceID: ni.device.resourceID,
    useRetrieve: useTestDeviceResult,
    useDelete,
    useRename,
    useConnectModal: () => async () => null,
    location: { value: () => "" },
  }),
};

const SOURCE: Device.SelectSource = {
  typeName: "NI device",
  List: Device.createTypedList<
    ni.device.RetrieveRequest,
    ni.device.Device,
    ni.device.RetrieveSingleParams
  >({
    source: (c) => c.ni.devices,
    name: "Spec devices",
    resourceName: "spec device",
    schema: ni.device.deviceZ,
    block: "ni-device-select",
  }),
  resourceID: ni.device.resourceID,
  retrieve: async (c, key) => {
    const { rack } = await c.ni.devices.retrieve({ key });
    return { rack, configured: true };
  },
};

const DEVICE_ICON = <Icon.Device />;

const SpecSelect = (): ReactElement => (
  <Device.Select icon={DEVICE_ICON} source={SOURCE} onConfigure={() => {}} />
);

const formZ = z.object({
  config: z.object({ device: z.string() }),
  rack: z.number().optional(),
});

interface ModalSelectProps {
  deviceKey: string;
}

const ModalSelect: Modals.Content<ModalSelectProps, void> = ({ deviceKey }) => {
  const methods = Form.use({
    schema: formZ,
    values: { config: { device: deviceKey } },
  });
  return (
    <Form.Form<typeof formZ> {...methods}>
      <SpecSelect />
    </Form.Form>
  );
};

const useOpen = Modals.create(ModalSelect);

const Opener = ({ deviceKey }: ModalSelectProps): ReactElement => {
  const open = useOpen();
  return <button onClick={() => open({ deviceKey })}>Open modal</button>;
};

const renderSelect = async (
  deviceKey: string,
  as = client,
  ui: ReactElement = <SpecSelect />,
): Promise<void> => {
  await renderWithDeviceForm(
    <Tree.Provider items={ITEMS}>
      {ui}
      <Modals.Stack />
    </Tree.Provider>,
    { deviceKey, client: as },
  );
};

const openMenu = async (target: HTMLElement): Promise<HTMLElement> => {
  fireEvent.contextMenu(target);
  return await screen.findByRole("menu");
};

// Until the search answers, the list can unmount a row of its first page, and an event
// on that row is lost.
const findOption = async (name: string): Promise<HTMLElement> => {
  await searchList(client, "Search spec devices...", name);
  return screen.getByRole("option", { name: new RegExp(name) });
};

describe("Device.Select menu", () => {
  it("should open the menu of the chosen device, without the items of a tree", async () => {
    const dev = await createTestDevice(client);
    await renderSelect(dev.key);
    const menu = await openMenu(await findDialogTriggerByText(dev.name));
    await within(menu).findByText("Edit connection");
    within(menu).getByText("Copy");
    within(menu).getByText("Delete");
    within(menu).getByText("Reload Console");
    expect(within(menu).queryByText("Move to new folder")).toBeNull();
  });

  it("should rename the device in the field, with no key of the tree", async () => {
    const dev = await createTestDevice(client);
    await renderSelect(
      dev.key,
      client,
      <Shortcut.Provider
        bindings={{ [ContextMenu.RENAME_COMMAND]: ["F2"] }}
        os={SHORTCUT_OS}
      >
        <SpecSelect />
      </Shortcut.Provider>,
    );
    const menu = await openMenu(await findDialogTriggerByText(dev.name));
    const item = (await within(menu).findByText("Rename")).closest("button");
    expect(item?.querySelector('[aria-label="shortcut"]')).toBeNull();
    fireEvent.click(within(menu).getByText("Rename"));
    const field = await awaitTextEditingElement();
    expect(field.textContent).toEqual(dev.name);
    const name = uniqueName("renamed");
    commitTextEdit(field, name);
    await waitFor(async () =>
      expect((await client.ni.devices.retrieve({ key: dev.key })).name).toBe(name),
    );
    await findDialogTriggerByText(name);
    await awaitTextEditingExit();
  });

  it("should rename a device in the open list, and keep the list open", async () => {
    const [chosen, other] = await Promise.all([
      createTestDevice(client),
      createTestDevice(client),
    ]);
    await renderSelect(chosen.key);
    fireEvent.click(await findDialogTriggerByText(chosen.name));
    const option = await findOption(other.name);
    const menu = await openMenu(option);
    fireEvent.click(await within(menu).findByText("Rename"));
    const field = await awaitTextEditingElement();
    expect(field.textContent).toEqual(other.name);
    expect(option.contains(field)).toBe(true);
    const name = uniqueName("renamed");
    commitTextEdit(field, name);
    await waitFor(async () =>
      expect((await client.ni.devices.retrieve({ key: other.key })).name).toBe(name),
    );
    await awaitTextEditingExit();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });

  it("should offer no Rename for a type that has none", async () => {
    const dev = await createTestDevice(client);
    const onLoad = vi.fn();
    const SpecMenu: Tree.Menu = ({ onRename }) => {
      onLoad(onRename);
      return null;
    };
    await renderWithDeviceForm(
      <Tree.Provider items={{ ni_device: Tree.createItem({ Menu: SpecMenu }) }}>
        <SpecSelect />
      </Tree.Provider>,
      { deviceKey: dev.key, client },
    );
    fireEvent.contextMenu(await findDialogTriggerByText(dev.name));
    await waitFor(() => expect(onLoad).toHaveBeenCalled());
    expect(onLoad).toHaveBeenLastCalledWith(undefined);
  });

  it("should close the list when an item of its menu acts", async () => {
    const dev = await createTestDevice(client);
    await renderSelect(dev.key);
    fireEvent.click(await findDialogTriggerByText(dev.name));
    const menu = await openMenu(await findOption(dev.name));
    // An item that opens a dialog closes the list in any case.
    fireEvent.click(await within(menu).findByText("Copy"));
    await waitFor(() => expect(screen.queryByRole("option")).toBeNull());
  });

  it("should delete a device from its menu in the list", async () => {
    const [chosen, other] = await Promise.all([
      createTestDevice(client),
      createTestDevice(client),
    ]);
    await renderSelect(chosen.key);
    fireEvent.click(await findDialogTriggerByText(chosen.name));
    const menu = await openMenu(await findOption(other.name));
    fireEvent.click(await within(menu).findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${other.name}?`);
    expect(screen.queryByRole("option", { name: new RegExp(other.name) })).toBeNull();
    fireEvent.click(await findLastEnabledButton("Delete"));
    await waitFor(async () => {
      const left = await client.ni.devices.retrieve({
        where: { key: { in: [chosen.key, other.key] } },
      });
      expect(left.map(({ key }) => key)).toEqual([chosen.key]);
    });
    await findDialogTriggerByText(chosen.name);
  });

  it("should offer a viewer no item that changes the device", async () => {
    const dev = await createTestDevice(client);
    const viewer = await createTestClientWithGrants(client, {
      retrieve: [ni.device.TYPE_RESOURCE_ID],
    });
    await renderSelect(dev.key, viewer);
    const menu = await openMenu(await findDialogTriggerByText(dev.name));
    await within(menu).findByText("Copy");
    expect(within(menu).queryByText("Edit connection")).toBeNull();
    expect(within(menu).queryByText("Rename")).toBeNull();
    expect(within(menu).queryByText("Delete")).toBeNull();
  });

  it("should keep the form on screen while the menu loads", async () => {
    const dev = await createTestDevice(client);
    const pending = new Promise<never>(() => {});
    const onLoad = vi.fn();
    const LoadingMenu: Tree.Menu = () => {
      onLoad();
      return use(pending);
    };
    await renderWithDeviceForm(
      <Tree.Provider items={{ ni_device: Tree.createItem({ Menu: LoadingMenu }) }}>
        <Suspense fallback="Loading form">
          <SpecSelect />
        </Suspense>
      </Tree.Provider>,
      { deviceKey: dev.key, client },
    );
    const menu = await openMenu(await findDialogTriggerByText(dev.name));
    await waitFor(() => expect(onLoad).toHaveBeenCalled());
    await expectAlways(() => expect(screen.queryByText("Loading form")).toBeNull());
    within(menu).getByRole("menuitem", { name: /Reload Console/ });
  });

  it("should open no menu in a modal", async () => {
    const dev = await createTestDevice(client);
    await renderSelect("", client, <Opener deviceKey={dev.key} />);
    fireEvent.click(await screen.findByText("Open modal"));
    const trigger = await findDialogTriggerByText(dev.name);
    fireEvent.contextMenu(trigger);
    await expectAlways(() => expect(screen.queryByRole("menu")).toBeNull());
  });
});
