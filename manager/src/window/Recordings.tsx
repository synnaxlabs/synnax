// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { Activity } from "@/activity";
import { Group } from "@/window/Group";

// A list up to this long always shows in full.
const MAX_WHOLE = 3;

export interface RecordingsProps extends Activity.ListProps {
  activities: installation.Activity[];
  title?: string;
}

/** The group that lists what a stop of the Core interrupts. */
export const Recordings = ({
  title,
  activities,
  ...rest
}: RecordingsProps): ReactElement => (
  <Group title={title} scrolls={activities.length > MAX_WHOLE}>
    <Activity.List activities={activities} {...rest} />
  </Group>
);
