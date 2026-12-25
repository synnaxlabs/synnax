// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { Activities, type ActivitiesProps } from "@/feature/core/Activities";
import { useInfo } from "@/feature/core/poll";
import { Modals } from "@/platform/modals";

const ConfirmRestart = ({
  close,
  ...initial
}: Modals.ContentProps<ActivitiesProps, boolean>): ReactElement => {
  // A recording can start, and the disk can fill, while the question is open.
  const { activities, diskFull } = useInfo()?.state ?? initial;
  const { message, detail } = installation.describeRestart(activities);
  return (
    <Modals.ConfirmLayout
      title="Restart the Core"
      icon={<Icon.Refresh />}
      message={message}
      description={detail}
      confirm={{
        label: "Restart",
        variant: activities.length > 0 ? "error" : "success",
      }}
      onConfirm={() => close(true)}
      onCancel={() => close(false)}
    >
      <Activities activities={activities} diskFull={diskFull} />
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
