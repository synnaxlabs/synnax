// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Arc } from "@synnaxlabs/pluto";

import { TaskControls } from "@/feature/arc/editor/controls";
import { ContextMenu } from "@/platform/context-menu";
import { Panel } from "@/platform/panel";
import { Session } from "@/session";

const EXTRA_MENU_ITEMS = <ContextMenu.ReloadConsoleItem />;

export const Text = () => {
  // Background tabs stay mounted, so an ungated autofocus lets any of them take the
  // cursor from the focused tab.
  const getTabIsFocused = Session.Panel.useGetTabIsFocused();
  const openTab = Panel.useOpenTab();
  const openResource = (id: resource.ID) =>
    openTab({ variant: "resource", resource: id });
  return (
    <>
      <Arc.Text.Editor
        autoFocus={getTabIsFocused()}
        extraMenuItems={EXTRA_MENU_ITEMS}
        openResource={openResource}
      />
      <TaskControls.TaskControls />
    </>
  );
};
