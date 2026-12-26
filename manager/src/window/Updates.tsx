// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Group, Line } from "@/window/Group";

export interface UpdatesProps {
  /** Called when a button needs an answer before it acts. */
  onAsk: (question: Core.Question) => void;
}

const Waiting = ({ onAsk }: UpdatesProps): ReactElement => {
  const core = Native.useCore();
  return (
    <>
      <Line label="Version">
        <Text.Text level="small" color={10}>
          {core.update?.to} installs after recording
        </Text.Text>
        <Change.Button size="tiny" change={{ type: "cancel_update" }}>
          Cancel update
        </Change.Button>
      </Line>
      <Line>
        <Text.Text level="small" color={9} overflow="fade" grow>
          {installation.describeWait(core.state?.activities ?? [])}
        </Text.Text>
        {Core.canAsk("resume_update", core) && (
          <Button.Button
            size="tiny"
            disabled={Core.isWaiting(core)}
            onClick={() => onAsk("resume_update")}
          >
            Update now
            <Change.Lock />
          </Button.Button>
        )}
      </Line>
    </>
  );
};

const Offer = ({ onAsk }: UpdatesProps): ReactElement | null => {
  const core = Native.useCore();
  const { latest, refused, state, update } = core;
  const waiting = Core.isWaiting(core);
  if (update?.phase === "running")
    return (
      <Text.Text level="small" color={9} status="loading">
        <Status.Indicator variant="loading" />
        {update.to == null ? "Checking the file" : `Getting ${update.to}`}
      </Text.Text>
    );
  if (Core.canAsk("update", core))
    return (
      <Button.Button
        variant="text"
        size="small"
        level="small"
        weight={500}
        textColor="var(--pluto-secondary-z)"
        className={CSS.BE("window", "update")}
        disabled={waiting}
        onClick={() => onAsk("update")}
      >
        <Icon.Download />
        Update to {latest}
      </Button.Button>
    );
  // The failure has the same button until the person dismisses it.
  if (latest != null && latest === refused && update == null && Core.canUpdate(core))
    return (
      <Change.Button size="tiny" change={{ type: "retry_update" }}>
        Allow {refused} again
      </Change.Button>
    );
  if (latest == null && Core.canAsk("go_back", core))
    return (
      <Button.Button size="tiny" disabled={waiting} onClick={() => onAsk("go_back")}>
        Go back to {state?.goBack?.version}
        <Change.Lock />
      </Button.Button>
    );
  return null;
};

const Check = (): ReactElement | null => {
  const { check, latest } = Native.useCore();
  if (check === "checking")
    return (
      <Text.Text level="small" color={9} status="loading">
        <Status.Indicator variant="loading" />
        Checking…
      </Text.Text>
    );
  if (check !== "done" || latest != null) return null;
  return (
    <Text.Text level="small" color={9}>
      Up to date
    </Text.Text>
  );
};

/** @returns whether the tool removes the Core. On Windows, the settings do that. */
const useCanUninstall = (): boolean => {
  const { platform } = Native.useBridge();
  const core = Native.useCore();
  return platform === "macos" && Core.canAsk("uninstall", core);
};

const MoreMenu = ({ onAsk }: UpdatesProps): ReactElement => {
  const { checkRelease, chooseFile } = Native.useBridge();
  const core = Native.useCore();
  const { close } = Dialog.useContext();
  const waiting = Core.isWaiting(core);
  const canUninstall = useCanUninstall();
  return (
    <Menu.Menu
      onChange={{
        check: () => {
          close();
          checkRelease();
        },
        file: () => {
          close();
          chooseFile();
        },
        uninstall: () => {
          close();
          onAsk("uninstall");
        },
      }}
    >
      {Core.canUpdate(core) && (
        <>
          <Menu.Item itemKey="check" disabled={core.check === "checking"}>
            <Icon.Refresh />
            Check for updates
          </Menu.Item>
          <Menu.Item itemKey="file" disabled={waiting}>
            <Icon.File />
            Update from a file…
          </Menu.Item>
        </>
      )}
      {canUninstall && Core.canUpdate(core) && <Menu.Divider />}
      {canUninstall && (
        <Menu.Item itemKey="uninstall" disabled={waiting}>
          <Icon.Delete />
          Uninstall the Core…
        </Menu.Item>
      )}
    </Menu.Menu>
  );
};

const More = ({ onAsk }: UpdatesProps): ReactElement => (
  <Dialog.Frame>
    <Dialog.Trigger
      hideCaret
      variant="text"
      size="tiny"
      textColor={8}
      tooltip="More"
      aria-label="More"
    >
      <Icon.KebabMenu />
    </Dialog.Trigger>
    <Menu.Dialog>
      <MoreMenu onAsk={onAsk} />
    </Menu.Dialog>
  </Dialog.Frame>
);

/** The version of the Core, and each way to change or remove it. */
export const Updates = ({ onAsk }: UpdatesProps): ReactElement => {
  const core = Native.useCore();
  const canUninstall = useCanUninstall();
  if (Core.isUpdateWaiting(core)) return <Waiting onAsk={onAsk} />;
  return (
    <>
      <Line label="Version">
        <Text.Text level="small" color={10}>
          {core.state?.version}
        </Text.Text>
        <Check />
        <Offer onAsk={onAsk} />
        {(Core.canUpdate(core) || canUninstall) && <More onAsk={onAsk} />}
      </Line>
      {core.check === "failed" && (
        <Text.Text level="small" status="warning" overflow="wrap">
          Can't reach docs.synnaxlabs.com. Check the internet connection, or update from
          a file.
        </Text.Text>
      )}
    </>
  );
};

/**
 * Says that the last update failed, and why, and allows a version again that the Core
 * refuses since then. Empty when the update did not fail.
 */
export const UpdateFailure = (): ReactElement | null => {
  const { dismissUpdate } = Native.useBridge();
  const { update } = Native.useCore();
  if (update?.phase !== "failed") return null;
  const dismiss = (
    <Button.Button size="tiny" onClick={dismissUpdate}>
      Dismiss
    </Button.Button>
  );
  return (
    <Group>
      <Line
        label={
          <Text.Text el="span" level="small" status="error">
            <Status.Indicator variant="error" />
            {installation.describeUpdateFailure(update)}
          </Text.Text>
        }
      >
        <Text.Text level="small" color={9}>
          {Core.formatTime(update.updated)}
        </Text.Text>
        {!update.refused && dismiss}
      </Line>
      <Text.Text
        level="small"
        color={9}
        overflow="wrap"
        className={CSS.BE("window", "error")}
      >
        {strings.completeSentence(update.error ?? "")}
      </Text.Text>
      {update.refused && (
        <>
          <Text.Text level="small" color={9} overflow="wrap">
            The Core put the data back. Fix the cause before you install {update.to}{" "}
            again.
          </Text.Text>
          <Line>
            <Change.Button size="tiny" change={{ type: "retry_update" }}>
              Allow {update.to} again
            </Change.Button>
            {dismiss}
          </Line>
        </>
      )}
    </Group>
  );
};
