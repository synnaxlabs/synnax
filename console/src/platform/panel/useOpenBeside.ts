// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, query, type resource } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { useOpenResourceAsync } from "@/platform/panel/useOpenResource";
import type { OpenTabOptions } from "@/platform/panel/useOpenTab";
import { Session } from "@/session";

/**
 * Returns a callback that opens a resource in a split to the right of the focused tab
 * of the selected panel. With no focused tab, or for a resource of another project, it
 * opens the resource as a plain open does.
 */
export const useOpenBeside = (): ((id: resource.ID) => void) => {
  const client = Synnax.useWindow();
  const open = useOpenResourceAsync();
  const handleError = Status.useErrorHandler();
  const getSelected = Session.Panel.useGetSelected();
  const getFocusedTab = Session.Panel.useGetFocusedTab();
  return (id) => {
    const panelKey = getSelected();
    const tabKey = getFocusedTab(panelKey);
    const current =
      panelKey == null ? undefined : client?.panels.watch(panelKey).getCached();
    const leaf =
      query.isLive(current) && tabKey != null
        ? panel.tabLeafPath(current.root, tabKey)
        : undefined;
    const options: OpenTabOptions | undefined =
      leaf == null ? undefined : { placement: { leaf, location: "right" } };
    handleError(async () => await open(id, options), "Failed to open resource");
  };
};
