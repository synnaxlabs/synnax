// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/FolderSummary.css";

import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Channel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useFolderFaults } from "@/feature/channel/DeviceFaults";
import { CSS } from "@/platform/css";
import type { Group } from "@/platform/group";

/** How many channels a folder holds, and whether a device that feeds one has a problem. */
export const FolderSummary = ({ group }: Group.SummaryProps): ReactElement => {
  const { data: count } = Channel.useResultCountWithin({ group });
  const faults = useFolderFaults(group);
  const isError = faults.some(({ variant }) => variant === "error");
  return (
    <>
      {faults.length > 0 && (
        <Tooltip.Dialog location="right">
          <Text.Text level="small">
            {faults.map(({ name, message }) => `${name}: ${message}`).join(", ")}
          </Text.Text>
          <Status.Indicator variant={isError ? "error" : "warning"} />
        </Tooltip.Dialog>
      )}
      <Text.Text
        el="span"
        level="small"
        color={9}
        className={CSS.B("channel-folder-count")}
      >
        {count}
      </Text.Text>
    </>
  );
};
