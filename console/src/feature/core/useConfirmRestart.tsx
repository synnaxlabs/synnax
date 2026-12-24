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

import { useInfo } from "@/feature/core/poll";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";

interface ActivitiesProps {
  activities: installation.Activity[];
}

/** Lists what a restart interrupts. */
const Activities = ({ activities }: ActivitiesProps): ReactElement => (
  <Flex.Box
    el="ul"
    y
    gap="small"
    aria-label="Recording now"
    className={CSS.BE("core-service", "activities")}
  >
    {activities.map((activity) => (
      <Text.Text
        el="li"
        key={`${activity.type}:${activity.name}:${activity.started.toString()}`}
        color={10}
        gap="medium"
      >
        <Icon.Database />
        <Text.Text el="span" color={10} overflow="fade" grow>
          {activity.name}
        </Text.Text>
        {installation.staysStopped(activity) ? (
          <Text.Text el="span" level="small" status="warning">
            Stays stopped
          </Text.Text>
        ) : (
          <Telem.Text.TimeSpanSince el="span" level="small" color={9} format="semantic">
            {activity.started}
          </Telem.Text.TimeSpanSince>
        )}
      </Text.Text>
    ))}
  </Flex.Box>
);

const ConfirmRestart = ({
  activities: initial,
  close,
}: Modals.ContentProps<ActivitiesProps, boolean>): ReactElement => {
  // A recording can start while the question is open.
  const activities = useInfo()?.state.activities ?? initial;
  const { message, detail } = installation.describeRestart(activities);
  const interrupts = activities.length > 0;
  return (
    <Modals.ConfirmLayout
      title="Restart the Core"
      icon={<Icon.Refresh />}
      message={message}
      description={detail}
      confirm={{ label: "Restart", variant: interrupts ? "error" : undefined }}
      onConfirm={() => close(true)}
      onCancel={() => close(false)}
    >
      {interrupts && (
        <Activities
          // The tasks that a person must start again come first.
          activities={activities.toSorted(
            (a, b) =>
              Number(installation.staysStopped(b)) -
              Number(installation.staysStopped(a)),
          )}
        />
      )}
    </Modals.ConfirmLayout>
  );
};

/**
 * Opens a confirm of a restart that lists the recordings that it interrupts, and keeps
 * the list current while it is open. Resolves with true when the person confirms.
 */
export const useConfirmRestart = Modals.createPrompt<boolean, ActivitiesProps>(
  ConfirmRestart,
);
