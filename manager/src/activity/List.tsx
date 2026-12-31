// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/activity/List.css";

import { installation } from "@synnaxlabs/client/installation/internal";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";

interface NoteProps {
  activity: installation.Activity;
  markStaysStopped: boolean;
  diskFull: boolean;
}

const Note = ({ activity, markStaysStopped, diskFull }: NoteProps): ReactElement => {
  if (markStaysStopped && installation.staysStopped(activity))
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

const Item = (props: NoteProps): ReactElement => (
  <Text.Text el="li" color={10} gap="medium" className={CSS.BE("activity", "item")}>
    {props.diskFull ? (
      <Icon.DatabaseOff />
    ) : (
      <Icon.Database className={CSS.BE("activity", "icon")} />
    )}
    <Text.Text el="span" color={10} overflow="fade" grow>
      {props.activity.name}
    </Text.Text>
    <Note {...props} />
  </Text.Text>
);

export interface ListProps extends Omit<Flex.BoxProps<"ul">, "el" | "children"> {
  activities: installation.Activity[];
  /** Whether to mark each task that a person must start again after a stop. */
  markStaysStopped?: boolean;
  /** Whether the Core saves nothing of what the activities record. */
  diskFull?: boolean;
}

/** Lists what a stop of the Core interrupts, or says that nothing records. */
export const List = ({
  activities,
  markStaysStopped = false,
  diskFull = false,
  className,
  ...rest
}: ListProps): ReactElement => (
  <Flex.Box
    el="ul"
    y
    empty
    aria-label={diskFull ? "Not being saved" : "Recording now"}
    className={CSS.cls(CSS.B("activity"), className)}
    {...rest}
  >
    {activities.map((activity) => (
      <Item
        key={`${activity.type}:${activity.name}:${activity.started.toString()}`}
        activity={activity}
        markStaysStopped={markStaysStopped}
        diskFull={diskFull}
      />
    ))}
    {activities.length === 0 && (
      <Text.Text el="li" color={9} gap="medium" className={CSS.BE("activity", "item")}>
        <Icon.DatabaseOff />
        Nothing recording
      </Text.Text>
    )}
  </Flex.Box>
);
