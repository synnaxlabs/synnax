// Copyright 2026 Synnax Labs, Inc.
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
import type { ReactElement } from "react";

import { Impact } from "@/platform/impact";
import { Modals } from "@/platform/modals";

const ARC_TYPES: resource.ID["type"][] = ["arc", "arc_folder"];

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
  const users = ARC_TYPES.includes(id.type) ? "Arc imports" : "scripts";
  // Arc and calculations read channels alone, and only their handles have a plan.
  const description =
    changeOf != null
      ? "Arc programs and calculations follow. Files and scripts that name the old handle stop working."
      : `Files and ${users} name it by this handle. The old one stops working.`;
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
        description,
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
