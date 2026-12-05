// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel } from "@synnaxlabs/client";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Access, Panel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  CLOSE_TAB_COMMAND,
  OVERLAY_COMMAND,
  RENAME_TAB_COMMAND,
} from "@/feature/panel/commands";
import { Panel as PlatformPanel } from "@/platform/panel";
import { Session } from "@/session";

interface CloseHandlerProps {
  loading: boolean;
}

const CloseHandler = ({ loading }: CloseHandlerProps): null => {
  const tabKey = Panel.useTabKey();
  const dispatch = Panel.useSingleDispatch();
  const isOverlaid = Session.Panel.useSelectIsTabOverlaid();
  const sessionDispatch = Session.useDispatch();
  Shortcut.useCommand(CLOSE_TAB_COMMAND, () => {
    // Holds the key until access loads, so that it never closes the window instead.
    if (loading) return;
    if (isOverlaid) sessionDispatch(Session.Panel.stopOverlaying({}));
    dispatch(panel.removeTab({ key: tabKey }));
  });
  return null;
};

const Close = (): ReactElement | null => {
  const canEdit = PlatformPanel.useCanEditActive();
  if (canEdit === false) return null;
  return <CloseHandler loading={canEdit == null} />;
};

const RenameHandler = (): null => {
  const tabKey = Panel.useTabKey();
  Shortcut.useCommand(RENAME_TAB_COMMAND, () => PlatformPanel.editTabName(tabKey));
  return null;
};

// Split out because useTabResource throws on a view tab.
const ResourceRename = (): ReactElement | null => {
  const resource = Panel.useTabResource({});
  const canRename = Access.useUpdateGranted(resource);
  return canRename ? <RenameHandler /> : null;
};

const Rename = (): ReactElement | null =>
  Panel.useTabVariant({}) === "resource" ? <ResourceRename /> : null;

// The tab is already focused, so overlaying needs no selection.
const OverlayHandler = (): null => {
  const isOverlaid = Session.Panel.useSelectIsTabOverlaid();
  const dispatch = Session.useDispatch();
  Shortcut.useCommand(OVERLAY_COMMAND, () =>
    dispatch(
      isOverlaid ? Session.Panel.stopOverlaying({}) : Session.Panel.startOverlaying({}),
    ),
  );
  return null;
};

/** Provides the commands of the focused tab. Mount it in the tab's area. */
export const TabCommands = (): ReactElement => (
  <>
    <Close />
    <Rename />
    <OverlayHandler />
  </>
);
