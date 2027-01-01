// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type impact, PathError, type resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Resource, Synnax } from "@synnaxlabs/pluto";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Impact } from "@/platform/impact";
import { Modals } from "@/platform/modals";

/** What a prompt calls a record of each type. Any other type is a device. */
const KINDS: Partial<Record<resource.Type, string>> = {
  arc: "Arc",
  arc_folder: "folder",
  certificate: "certificate",
  channel: "channel",
  group: "folder",
  icd: "ICD",
  lineplot: "line plot",
  log: "log",
  panel: "panel",
  project: "project",
  schematic: "schematic",
  secret: "secret",
  table: "table",
  task: "task",
  video: "video",
};

const ARC_TYPES: resource.Type[] = ["arc", "arc_folder"];

/**
 * The types whose handle does not follow the name. An NI handle comes from the alias in
 * NI MAX, and an EtherCAT one holds the handle of the master.
 */
const FIXED_TYPES: resource.Type[] = [
  ...ARC_TYPES,
  "ethercat_slave",
  "ni_chassis",
  "ni_device",
];

/**
 * Says what refers to a record by its handle, and what a new handle costs. planned says
 * that the Core changes the Arc automations and calculations that use the handle.
 */
const describe = (type: resource.Type, planned: boolean): string => {
  const kind = KINDS[type] ?? "device";
  let users = "Scripts";
  let broken = "scripts";
  if (ARC_TYPES.includes(type)) {
    users = "Scripts and Arc imports";
    broken = "scripts and imports";
  } else if (planned) {
    // Files name channels alone by their handles.
    users = "Files, scripts, and Arc automations";
    broken = "files and scripts";
  }
  const refer = `${users} refer to this ${kind} by its handle.`;
  const stop = `${broken} that use the old handle stop working.`;
  if (FIXED_TYPES.includes(type)) return `${refer} ${strings.capitalize(stop)}`;
  return `${refer} A handle you set no longer follows the name, and ${stop} We recommend that you rename the ${kind} instead.`;
};

export interface ChangeMenuItemProps {
  id: resource.ID;
  /**
   * Returns the change that gives the record a handle. With it, the change dialog shows
   * the records that change with the handle before it applies.
   */
  changeOf?: (handle: string) => impact.Change;
}

/**
 * Changes the handle of a record. Render it under the Rename item, under the same
 * condition.
 */
export const ChangeMenuItem = ({ id, changeOf }: ChangeMenuItemProps): ReactElement => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const prompt = Modals.useRename();
  const plan = Impact.useDialog();
  const handleClick = () =>
    handleError(async () => {
      if (client == null) return;
      const current = await Resource.retrieveHandle(client, id);
      const save = async (handle: string): Promise<boolean> => {
        if (changeOf == null) {
          await Resource.changeHandle(client, id, handle);
          return true;
        }
        let refusal: Error | undefined;
        const applied = await plan({
          change: changeOf(handle),
          names: [current],
          onRefused: (error) => {
            if (!PathError.matchExact(error) || error.path.at(-1) !== "handle")
              return false;
            refusal = Resource.handleRefusal(error);
            return true;
          },
        });
        if (refusal != null) throw refusal;
        return applied != null;
      };
      await prompt({
        initialValue: current,
        label: "Handle",
        title: "Handle",
        icon: <Icon.Handle />,
        description: describe(id.type, changeOf != null),
        save,
      });
    }, "Failed to change handle");
  return (
    <Menu.Item itemKey="changeHandle" onClick={handleClick}>
      <Icon.Handle />
      Change handle
    </Menu.Item>
  );
};
