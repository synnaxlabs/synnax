// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

export interface ActivitiesProps {
  activities: installation.Activity[];
  /** Whether the Core saves nothing of what the activities record. */
  diskFull: boolean;
}

interface NoteProps {
  activity: installation.Activity;
  diskFull: boolean;
}

const Note = ({ activity, diskFull }: NoteProps): ReactElement => {
  if (installation.staysStopped(activity))
    return (
      <Text.Text el="span" level="small" status="warning">
        Stays stopped
      </Text.Text>
    );
  if (diskFull)
    return (
      <Text.Text el="span" level="small" status="error">
        Not saved
      </Text.Text>
    );
  return (
    <Telem.Text.TimeSpanSince el="span" level="small" color={9} format="semantic">
      {activity.started}
    </Telem.Text.TimeSpanSince>
  );
};

/**
 * Lists what a stop of the Core interrupts, and first the tasks that a person must
 * start again. Renders nothing when there is nothing to list.
 */
export const Activities = ({
  activities,
  diskFull,
}: ActivitiesProps): ReactElement | null => {
  if (activities.length === 0) return null;
  const sorted = activities.toSorted(
    (a, b) =>
      Number(installation.staysStopped(b)) - Number(installation.staysStopped(a)),
  );
  return (
    <Flex.Box
      el="ul"
      y
      gap="small"
      aria-label={diskFull ? "Not being saved" : "Recording now"}
      className={CSS.BE("core-service", "activities")}
    >
      {sorted.map((activity) => (
        <Text.Text
          el="li"
          key={`${activity.type}:${activity.name}:${activity.started.toString()}`}
          color={10}
          gap="medium"
        >
          {diskFull ? <Icon.DatabaseOff /> : <Icon.Database />}
          <Text.Text el="span" color={10} overflow="fade" grow>
            {activity.name}
          </Text.Text>
          <Note activity={activity} diskFull={diskFull} />
        </Text.Text>
      ))}
    </Flex.Box>
  );
};
