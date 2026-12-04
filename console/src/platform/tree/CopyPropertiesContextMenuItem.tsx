// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax as Client } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Synnax } from "@synnaxlabs/pluto";
import { binary } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { Resource } from "@/platform/tree/types";

/** Retrieves the record that a resource names. */
export interface Retrieve {
  (client: Client, key: string): Promise<unknown>;
}

export interface CopyPropertiesContextMenuItemProps {
  /** The resource whose record the item copies as JSON. */
  resource: Resource;
  retrieve: Retrieve;
}

/** Copies the record of a resource to the clipboard as JSON. */
export const CopyPropertiesContextMenuItem = ({
  resource,
  retrieve,
}: CopyPropertiesContextMenuItemProps): ReactElement | null => {
  const client = Synnax.use();
  if (client == null) return null;
  return (
    <Menu.CopyItem
      itemKey="copyData"
      text={async () =>
        binary.JSON_CODEC.encodeString(await retrieve(client, resource.id.key))
      }
      successMessage={{
        message: "Copied properties to clipboard",
        name: resource.name,
      }}
    >
      <Icon.JSON />
      Copy properties
    </Menu.CopyItem>
  );
};
