// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client/installation/internal";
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
export const Moving = ({ move }: MovingProps): ReactElement => (
  <Card>
    <div className={CSS.BE("page", "move")}>
      <Flex.Box x align="center" justify="between" gap="medium">
        <Text.Text color={11} weight={500} gap="medium">
          <Status.Indicator variant="loading" />
          Moving the data
        </Text.Text>
        {move.phase !== "switching" && (
          <Change.Button size="small" change={{ type: "cancel_move" }}>
            Cancel
          </Change.Button>
        )}
      </Flex.Box>
      <Text.Text level="small" color={9} overflow="fade">
        {`To ${move.to}`}
      </Text.Text>
      <Change.Progress {...Core.measureMove(move)} />
    </div>
  </Card>
);

/** How the last move of the data ended. Empty when there is nothing to say. */
export const Moved = (): ReactElement | null => {
  const { dismissMove, showOldData } = Native.useBridge();
  const core = Native.useCore();
  const { move, state } = core;
  if (move == null || Core.isMoving(core)) return null;
  const dismiss = (
    <Button.Button size="small" onClick={dismissMove}>
      Dismiss
    </Button.Button>
  );
  if (move.phase === "done")
    return (
      <Notice
        icon={<Icon.Check className={CSS.BE("page", "notice-icon")} />}
        title="The data moved"
        detail="The old folder is still there. Delete it when you no longer need it."
      >
        <Button.Button
          size="small"
          tooltip="Show the old folder"
          tooltipLocation="bottom"
          onClick={showOldData}
        >
          Show
        </Button.Button>
        {dismiss}
      </Notice>
    );
  const error = strings.completeSentence(move.error ?? "");
  return (
    <Notice
      icon={<Status.Indicator variant="error" />}
      status="error"
      title={Core.describeFailure({ type: "move" })}
      detail={
        state?.data === move.from ? `${error} The Core uses the old folder.` : error
      }
    >
      {dismiss}
    </Notice>
  );
};
