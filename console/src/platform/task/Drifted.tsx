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
import type { ReactElement } from "react";

/** Marks a running task whose saved configuration is not the deployed one. */
export const Drifted = (): ReactElement => (
  <Tooltip.Dialog>
    <Text.Text level="small">Configuration changed since deploy</Text.Text>
    <Text.Text level="small" status="warning">
      <Icon.Refresh />
    </Text.Text>
  </Tooltip.Dialog>
);
