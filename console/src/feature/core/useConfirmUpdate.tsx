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
import { Version } from "@/platform/version";

/** When to install an update. */
export type When = "now" | "idle";

interface ConfirmUpdateParams extends ActivitiesProps {
  /** The version of the Core now. */
  from: string;
  to: string;
  /** Whether the update waits already, so the only question is to install it now. */
  waiting: boolean;
}

const describe = (
  from: string,
  to: string,
  activities: installation.Activity[],
): installation.Prompt => {
  const { message, detail } = installation.describeUpdate(
    Version.format(from),
    Version.format(to),
  );
  if (activities.length === 0) return { message, detail };
  const interrupted = `An update now interrupts ${installation.countRecordings(activities)}.${installation.describeLeftStopped(activities)}`;
  return { message, detail: `${interrupted} ${detail}` };
};

const ConfirmUpdate = ({
  close,
  from,
  to,
  waiting,
  ...initial
}: Modals.ContentProps<ConfirmUpdateParams, When>): ReactElement => {
  // A recording can start, and the disk can fill, while the question is open.
  const { activities, diskFull } = useInfo()?.state ?? initial;
  const { message, detail } = describe(from, to, activities);
  const interrupts = activities.length > 0;
  const canWait = interrupts && !waiting;
  const now = {
    label: "Update now",
    variant: interrupts ? ("error" as const) : ("success" as const),
  };
  return (
    <Modals.ConfirmLayout
      title="Update the Core"
      icon={<Icon.Download />}
      message={message}
      description={detail}
      alternative={canWait ? { ...now, onClick: () => close("now") } : undefined}
      confirm={
        canWait ? { label: "Update when nothing records", variant: "success" } : now
      }
      onConfirm={() => close(canWait ? "idle" : "now")}
      onCancel={() => close()}
    >
      <Activities activities={activities} diskFull={diskFull} />
    </Modals.ConfirmLayout>
  );
};

/**
 * Opens a confirm of an update that lists the recordings that it interrupts, and keeps
 * the list current while it is open. Resolves with the time that the person picks, or
 * null when they cancel.
 */
export const useConfirmUpdate = Modals.createPrompt<When, ConfirmUpdateParams>(
  ConfirmUpdate,
);
