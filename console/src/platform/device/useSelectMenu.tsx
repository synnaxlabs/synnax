// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Resource } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { ContextMenu } from "@/platform/context-menu";
import { Errors } from "@/platform/errors";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";

const FALLBACK = (
  <ContextMenu.Menu>
    <ContextMenu.ReloadConsoleItem />
  </ContextMenu.Menu>
);

interface DeviceMenuProps {
  id: resource.ID;
}

const DeviceMenu = ({ id }: DeviceMenuProps): ReactElement => {
  const Base = Tree.useItems()[id.type]?.Menu;
  const { data: resources = [] } = Resource.useResultMultiple({ ids: [id] });
  if (Base == null || resources.length === 0) return FALLBACK;
  return <Base resources={resources} />;
};

/**
 * @returns the menu that a select opens on a device: the menu of the device in the
 * Devices toolbar, without the items that need the toolbar. Undefined in a modal, where
 * a tab that an item opens would sit behind the modal.
 */
export const useSelectMenu = (
  resourceID: (key: string) => resource.ID,
): Menu.ContextMenuProps["menu"] | undefined => {
  const inModal = Modals.useInside();
  if (inModal) return undefined;
  // The menu can suspend, which would hide the form around the select.
  return ({ keys }) =>
    keys.length === 0 ? null : (
      <Errors.SuspenseBoundary loading={FALLBACK}>
        <DeviceMenu id={resourceID(keys[0])} />
      </Errors.SuspenseBoundary>
    );
};
