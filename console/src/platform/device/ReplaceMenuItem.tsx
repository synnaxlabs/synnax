// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Status as PStatus } from "@synnaxlabs/pluto";
import { type ComponentType, type ReactElement, useState } from "react";

import type { Adapter, ReplaceResult } from "@/platform/device/adapter";
import { findReplacements } from "@/platform/device/replace";
import { Modals } from "@/platform/modals";
import type { Tree } from "@/platform/tree";

/** Returns a function that says that a replace of the device with the name is done. */
export const useReportReplaced = (): ((
  name: string,
  result: ReplaceResult,
) => void) => {
  const addStatus = Status.useAdder();
  return (name, { restart }) =>
    addStatus({
      variant: "success",
      name,
      message: "Replaced device",
      description: restart ? "Start your tasks again." : undefined,
    });
};

const { useResult: useInUse } = Flux.createRetrieve<
  { devices: resource.ID[] },
  string[]
>({
  name: "Tasks of the devices",
  retrieve: async ({ client, query: { devices } }) => {
    const uses = await Promise.all(
      devices.map(
        async (id) => await client.tasks.retrieve({ where: { devices: [id] } }),
      ),
    );
    return devices.filter((_, i) => uses[i].length > 0).map(({ key }) => key);
  },
});

const NONE =
  "No free device of this model is connected. Connect the new one, and it shows up here.";
const TRIGGER_PROPS = { "aria-label": "New device" };

interface ReplaceModalParams {
  deviceKey: string;
}

export interface ReplaceMenuItemProps extends Pick<
  Tree.ContextMenuProps,
  "selection"
> {}

export interface CreateReplaceMenuItemArgs {
  adapter: Adapter;
  icon: Icon.ReactElement;
}

/** Creates the menu item that gives a device the hardware of a new one. */
export const createReplaceMenuItem = ({
  adapter: { useFound, useReplace, resourceID, replaceNote },
  icon,
}: CreateReplaceMenuItemArgs): ComponentType<ReplaceMenuItemProps> => {
  const Replace = ({
    deviceKey,
    close,
  }: Modals.ContentProps<ReplaceModalParams, void>): ReactElement | null => {
    const found = useFound();
    const [picked, setPicked] = useState<string>();
    const report = useReportReplaced();
    const old = found?.find((d) => d.key === deviceKey);
    const { update, variant } = useReplace({
      afterSuccess: ({ data }) => {
        close();
        report(old?.name ?? "", data);
      },
    });
    const busy = variant === "loading";
    Modals.useBusy(busy);
    const fits = found == null || old == null ? [] : findReplacements(old, found);
    // Nobody can have set up a task on a device that is not configured.
    const { data: inUse } = useInUse({
      devices: fits.filter((d) => d.configured).map((d) => resourceID(d.key)),
    });
    if (old == null) return null;
    const devices = fits.filter(
      (d) => !d.configured || inUse?.includes(d.key) === false,
    );
    const fresh = devices.filter((d) => !d.configured);
    const value =
      devices.find((d) => d.key === picked)?.key ??
      (fresh.length === 1 ? fresh[0].key : undefined);
    const next = devices.find((d) => d.key === value);
    const description = [
      "The new device takes its place. The name, tasks, and channels stay.",
      replaceNote,
      old.connected
        ? "The old device is still connected, so it comes back as a new one."
        : undefined,
      next?.configured === true
        ? `The name and settings of ${next.name} go away.`
        : undefined,
    ];
    return (
      <Modals.ConfirmLayout
        title="Device.Replace"
        icon={icon}
        message={`Replace ${old.name}`}
        description={description.filter((d) => d != null).join(" ")}
        confirm={{
          label: "Replace",
          variant: busy ? "loading" : next?.configured === true ? "error" : "success",
          disabled: value == null,
        }}
        cancel={{ disabled: busy }}
        onConfirm={() => {
          if (value != null) update({ key: old.key, replacement: value });
        }}
        onCancel={() => close()}
      >
        {devices.length === 0 ? (
          <Text.Text color={9}>{NONE}</Text.Text>
        ) : (
          <Input.Item label="New device">
            <Select.Simple
              resourceName="device"
              value={value}
              onChange={setPicked}
              icon={icon}
              triggerProps={TRIGGER_PROPS}
            >
              {devices.map((d) => (
                <Select.Item key={d.key} itemKey={d.key}>
                  <PStatus.Indicator status={d.status} tooltipLocation="left" />
                  {d.name}
                  <Text.Text color={9}>{d.location}</Text.Text>
                </Select.Item>
              ))}
            </Select.Simple>
          </Input.Item>
        )}
      </Modals.ConfirmLayout>
    );
  };
  const useReplaceModal = Modals.create<ReplaceModalParams>(Replace);

  const ReplaceMenuItem = ({
    selection: { ids },
  }: ReplaceMenuItemProps): ReactElement | null => {
    const id = resourceID(ids[0].key);
    const canUpdate = Access.useUpdateGranted(id);
    const canDelete = Access.useDeleteGranted(id);
    const open = useReplaceModal();
    if (ids.length !== 1 || !canUpdate || !canDelete) return null;
    return (
      <Menu.Item itemKey="replace" onClick={() => open({ deviceKey: ids[0].key })}>
        <Icon.Sync />
        Replace device
      </Menu.Item>
    );
  };
  return ReplaceMenuItem;
};
