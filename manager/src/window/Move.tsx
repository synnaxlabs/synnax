// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Card } from "@/window/Card";
import { Notice } from "@/window/Notice";

export interface MovingProps {
  move: installation.Move;
}

/** How far a move of the data is, with a button that gives it up during the copy. */
export const Moving = ({ move }: MovingProps): ReactElement => {
  const copying = move.phase !== "switching";
  return (
    <Card>
      <div className={CSS.BE("page", "move")}>
        <Flex.Box x align="center" justify="between" gap="medium">
          <Text.Text color={11} weight={500} gap="medium">
            <Status.Indicator variant="loading" />
            {move.older ? "Copying the data" : "Moving the data"}
          </Text.Text>
          {copying && (
            <Change.Button size="small" change={{ type: "cancel_move" }}>
              Cancel
            </Change.Button>
          )}
        </Flex.Box>
        <Text.Text level="small" color={9} overflow="fade">
          {`To ${move.to}`}
        </Text.Text>
        <Change.Progress {...Core.measureMove(move)} />
        {move.older && copying && (
          <Text.Text level="small" color={9}>
            Stay logged in until it is done.
          </Text.Text>
        )}
      </div>
    </Card>
  );
};

/** How the last move of the data ended. Empty when there is nothing to say. */
export const Moved = (): ReactElement | null => {
  const { dismissMove, showOldData } = Native.useBridge();
  const core = Native.useCore();
  const { move, state } = core;
  if (move == null || Core.isMoving(core)) return null;
  const { older } = move;
  const dismiss = (
    <Button.Button size="small" onClick={dismissMove}>
      Dismiss
    </Button.Button>
  );
  if (move.phase === "done")
    return (
      <Notice
        icon={<Icon.Check className={CSS.BE("page", "notice-icon")} />}
        title={older ? "The data is copied" : "The data moved"}
        detail={`The ${older ? "older" : "old"} folder is still there. Delete it when you no longer need it.`}
      >
        {/* The record of a copy does not have the folder of the older Core. */}
        {!older && (
          <Button.Button
            size="small"
            tooltip="Show the old folder"
            tooltipLocation="bottom"
            onClick={showOldData}
          >
            Show
          </Button.Button>
        )}
        {dismiss}
      </Notice>
    );
  // This Core can have the port of the older one now.
  const goBack =
    "The older folder is as it was. To start the older Core again, stop this Core first.";
  if (Core.isCopyCanceled(move))
    return (
      <Notice
        icon={<Icon.Info className={CSS.BE("page", "notice-icon")} />}
        title="The copy is canceled"
        detail={goBack}
      >
        {dismiss}
      </Notice>
    );
  const error = strings.completeSentence(move.error ?? "");
  let left = "";
  if (older) left = ` ${goBack}`;
  else if (state?.data === move.from) left = " The Core uses the old folder.";
  return (
    <Notice
      icon={<Status.Indicator variant="error" />}
      status="error"
      title={Core.describeMoveFailure(move)}
      detail={`${error}${left}`}
    >
      {dismiss}
    </Notice>
  );
};

export interface ReachProps {
  /** Called when the person wants to change which computers can connect. */
  onSettings: () => void;
}

/**
 * Says that a Core with older data serves only this computer, which its users do not
 * expect. Empty when others can connect, or once the person dismissed the result.
 */
export const Reach = ({ onSettings }: ReachProps): ReactElement | null => {
  const { move, state } = Native.useCore();
  if (move?.phase !== "done" || !move.older) return null;
  if (state?.settings?.listener?.networks !== "none") return null;
  return (
    <Notice
      icon={<Icon.Network />}
      title="Only this computer can connect"
      detail="To let others in, choose their networks."
    >
      <Button.Button size="small" onClick={onSettings}>
        Settings
      </Button.Button>
    </Notice>
  );
};
