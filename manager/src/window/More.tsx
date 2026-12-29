// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { Core } from "@/core";
import { Native } from "@/native";

export interface MoreProps {
  /** Called when an item needs an answer before it acts. */
  onAsk: (question: Core.Question) => void;
  /** Called when the person wants to use the data of an older Core. */
  onOlder: () => void;
}

const Items = ({ onAsk, onOlder }: MoreProps): ReactElement => {
  const { platform, change, checkRelease, chooseFile } = Native.useBridge();
  const core = Native.useCore();
  const { close } = Dialog.useContext();
  const waiting = Core.isWaiting(core);
  const updatable = Core.canUpdate(core);
  // On Windows, the settings of the system remove the Core.
  const removable = platform === "macos" && Core.canAsk("uninstall", core);
  const act = (action: () => void) => () => {
    close();
    action();
  };
  return (
    <Menu.Menu
      onChange={{
        support: act(() => change({ type: "support_file" })),
        older: act(onOlder),
        check: act(checkRelease),
        file: act(chooseFile),
        back: act(() => onAsk("go_back")),
        uninstall: act(() => onAsk("uninstall")),
      }}
    >
      <Menu.Item itemKey="support">
        <Icon.Export />
        Save support file
      </Menu.Item>
      <Menu.Item itemKey="older" disabled={waiting || !Core.isSettled(core)}>
        <Icon.Folder />
        Use data from an older Core…
      </Menu.Item>
      {updatable && (
        <>
          <Menu.Divider />
          <Menu.Item itemKey="check" disabled={core.check === "checking"}>
            <Icon.Refresh />
            Check for updates
          </Menu.Item>
          <Menu.Item itemKey="file" disabled={waiting}>
            <Icon.File />
            Update from a file…
          </Menu.Item>
          {Core.canAsk("go_back", core) && (
            <Menu.Item itemKey="back" disabled={waiting}>
              <Icon.Undo />
              Go back to {core.state?.goBack?.version}
            </Menu.Item>
          )}
        </>
      )}
      {removable && (
        <>
          <Menu.Divider />
          <Menu.Item itemKey="uninstall" disabled={waiting}>
            <Icon.Delete />
            Uninstall Core
          </Menu.Item>
        </>
      )}
    </Menu.Menu>
  );
};

/** The rare actions of the tool. */
export const More = (props: MoreProps): ReactElement => (
  <Dialog.Frame>
    <Dialog.Trigger hideCaret variant="text" size="small" textColor={9}>
      <Icon.KebabMenu />
      More
    </Dialog.Trigger>
    <Menu.Dialog>
      <Items {...props} />
    </Menu.Dialog>
  </Dialog.Frame>
);
