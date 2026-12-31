// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Badge } from "@synnaxlabs/lyra/badge";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import type { ReactElement } from "react";

export interface EditedBadgeProps {
  /** What the item is, such as "text style". */
  kind: string;
}

/** Shows that a built-in differs from the one that Synnax ships. */
export const EditedBadge = ({ kind }: EditedBadgeProps): ReactElement => (
  <Tooltip.Dialog location="bottom">
    <Text.Text level="small">
      This built-in {kind} differs from the one that Synnax ships.
    </Text.Text>
    <Badge.Badge status="warning">Edited</Badge.Badge>
  </Tooltip.Dialog>
);
