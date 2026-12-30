// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { Activities, type ActivitiesProps } from "@/feature/core/Activities";
import { useInfo } from "@/feature/core/poll";
import { Core } from "@/platform/core";
import { Modals } from "@/platform/modals";
import { Version } from "@/platform/version";

/** When to install an update. */
export type When = "now" | "idle";

interface ConfirmUpdateParams extends ActivitiesProps {
  /** The Core to update, or null for this one. */
  scope: Core.Scope | null;
  /** The version of the Core now. */
  from: string;
  to: string;
  /** Whether the update waits already, so the only question is to install it now. */
  waiting: boolean;
}

const Content = ({
  close,
  scope,
  from,
  to,
  waiting,
  ...initial
}: Modals.ContentProps<ConfirmUpdateParams, When>): ReactElement => {
  // A recording can start, and the disk can fill, while the question is open.
  const { activities, diskFull } = useInfo()?.state ?? initial;
  const { message, detail } = installation.describeUpdate(
    Version.format(from),
    Version.format(to),
    activities,
    scope?.name,
  );
  const interrupts = activities.length > 0;
  const canWait = interrupts && !waiting;
  const now = {
    label: "Update now",
    variant: interrupts ? ("error" as const) : ("success" as const),
  };
  return (
    <Modals.ConfirmLayout
      title={`Update ${scope?.name ?? "the Core"}`}
      icon={<Icon.Download />}
      message={message}
      description={detail}
      alternative={canWait ? { ...now, onClick: () => close("now") } : undefined}
      confirm={canWait ? { label: "After recording", variant: "success" } : now}
      onConfirm={() => close(canWait ? "idle" : "now")}
      onCancel={() => close()}
    >
      <Activities activities={activities} diskFull={diskFull} />
    </Modals.ConfirmLayout>
  );
};

const ConfirmUpdate = (
  props: Modals.ContentProps<ConfirmUpdateParams, When>,
): ReactElement => (
  <Core.ScopeProvider scope={props.scope}>
    <Content {...props} />
  </Core.ScopeProvider>
);

/**
 * Opens a confirm of an update that lists the recordings that it interrupts, and keeps
 * the list current while it is open. Resolves with the time that the person picks, or
 * null when they cancel.
 */
export const useConfirmUpdate = Modals.createPrompt<When, ConfirmUpdateParams>(
  ConfirmUpdate,
);
