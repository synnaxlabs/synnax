// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Status } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

/** The key of the status that the Core sets while its disk is full. */
export const DISK_FULL_STATUS_KEY = "storage_fault/disk_full";

/** Shows in the top bar only while the Core does not save data, as its disk is full. */
export const SavingIndicator = (): ReactElement | null => {
  const status = Status.useResult({ key: DISK_FULL_STATUS_KEY }).data;
  if (status == null) return null;
  return (
    <Tooltip.Dialog location={location.BOTTOM_LEFT}>
      {status.description}
      <Text.Text level="small" status="error" weight={500} role="status">
        <Icon.Warning />
        Not saving
      </Text.Text>
    </Tooltip.Dialog>
  );
};
