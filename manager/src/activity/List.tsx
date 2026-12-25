// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/activity/List.css";

import type { installation } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { Core } from "@/core";
import { CSS } from "@/css";

interface ItemProps {
  activity: installation.Activity;
  markStaysStopped: boolean;
}

const Item = ({ activity, markStaysStopped }: ItemProps): ReactElement => (
  <Text.Text el="li" color={10} gap="medium" className={CSS.BE("activity", "item")}>
    <Icon.Database className={CSS.BE("activity", "icon")} />
    <Text.Text el="span" color={10} overflow="fade" grow>
      {activity.name}
    </Text.Text>
    {markStaysStopped && Core.staysStopped(activity) ? (
      <Text.Text el="span" level="small" status="warning">
        Stays stopped
      </Text.Text>
    ) : (
      <Telem.Text.TimeSpanSince el="span" level="small" color={9} format="semantic">
        {activity.started}
      </Telem.Text.TimeSpanSince>
    )}
  </Text.Text>
);

export interface ListProps extends Omit<Flex.BoxProps<"ul">, "el" | "children"> {
  activities: installation.Activity[];
  /** Whether to mark each task that a person must start again after a stop. */
  markStaysStopped?: boolean;
}

/** Lists what a stop of the Core interrupts, or says that nothing records. */
export const List = ({
  activities,
  markStaysStopped = false,
  className,
  ...rest
}: ListProps): ReactElement => (
  <Flex.Box
    el="ul"
    y
    empty
    aria-label="Recording now"
    className={CSS.cls(CSS.B("activity"), className)}
    {...rest}
  >
    {activities.map((activity) => (
      <Item
        key={`${activity.type}:${activity.name}:${activity.started.toString()}`}
        activity={activity}
        markStaysStopped={markStaysStopped}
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
