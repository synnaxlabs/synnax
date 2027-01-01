// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type scale, task } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Scale, Task } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Page } from "@/platform/page";
import { Panel } from "@/platform/panel";
import { Scale as PlatformScale } from "@/platform/scale";
import type { Task as PlatformTask } from "@/platform/task";

interface LinkProps {
  name?: string;
  /** Shows for a record that the user cannot open, or that still loads. */
  fallback: string;
  onClick: () => void;
}

const Link = ({ name, fallback, onClick }: LinkProps): ReactElement =>
  name == null ? (
    <Text.Text level="small" color={9}>
      {fallback}
    </Text.Text>
  ) : (
    <Button.Button variant="text" size="small" onClick={onClick}>
      {name}
    </Button.Button>
  );

const ScaleLink = ({ scaleKey }: { scaleKey: scale.Key }): ReactElement => (
  <Link
    name={Scale.useResult({ key: scaleKey }).data?.name}
    fallback="a scale"
    onClick={Page.useOpen("library", PlatformScale.LIBRARY_SECTION, scaleKey)}
  />
);

const TaskLink = ({ taskKey }: { taskKey: task.Key }): ReactElement => {
  const open = Panel.useOpenResource();
  return (
    <Link
      name={Task.useResult({ key: taskKey }).data?.name}
      fallback="a task"
      onClick={() => open({ id: task.resourceID(taskKey) })}
    />
  );
};

export interface UnitSourceProps {
  stated: PlatformTask.StatedUnit;
  /** The task that gives the channel the unit. */
  taskKey: task.Key;
  /** The unit that the channel has now. */
  unit: string;
}

/** Names the scale or the task that sets the unit of a channel, and opens it. */
export const UnitSource = ({
  stated,
  taskKey,
  unit,
}: UnitSourceProps): ReactElement => (
  <Flex.Box
    x
    align="center"
    gap="tiny"
    wrap
    className={CSS.BE("channel-overview", "note")}
  >
    <Text.Text level="small" color={9}>
      {stated.unit === unit ? "Set by" : `The next deploy sets ${stated.unit}, from`}
    </Text.Text>
    {stated.scale == null ? (
      <TaskLink taskKey={taskKey} />
    ) : (
      <ScaleLink scaleKey={stated.scale} />
    )}
  </Flex.Box>
);
