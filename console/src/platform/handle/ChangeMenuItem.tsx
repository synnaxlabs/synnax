// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Resource, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Modals } from "@/platform/modals";

const ARC_TYPES: resource.ID["type"][] = ["arc", "arc_folder"];

export interface ChangeMenuItemProps {
  id: resource.ID;
}

/**
 * Changes the handle of a record. Render it under the Rename item, under the same
 * condition.
 */
export const ChangeMenuItem = ({ id }: ChangeMenuItemProps): ReactElement => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const prompt = Modals.useRename();
  const handleClick = () =>
    handleError(async () => {
      if (client == null) return;
      await prompt({
        initialValue: await Resource.retrieveHandle(client, id),
        label: "Handle",
        title: "Handle",
        icon: <Icon.Handle />,
        description: `Files and ${ARC_TYPES.includes(id.type) ? "Arc imports" : "scripts"} name it by this handle. The old one stops working.`,
        save: async (handle) => {
          await Resource.changeHandle(client, id, handle);
          return true;
        },
      });
    }, "Failed to change handle");
  return (
    <Menu.Item itemKey="changeHandle" onClick={handleClick}>
      <Icon.Handle />
      Change handle
    </Menu.Item>
  );
};
