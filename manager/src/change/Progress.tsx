// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Progress as Base } from "@synnaxlabs/lyra/progress";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import type { Core } from "@/core";

export interface ProgressProps extends Core.Progress {
  className?: string;
}

/** Shows how far a long change is. */
export const Progress = ({ value, label, className }: ProgressProps): ReactElement => (
  <Flex.Box y gap="medium" className={className}>
    <Base.Progress value={value} aria-label={label} />
    <Text.Text level="small" color={9}>
      {label}
    </Text.Text>
  </Flex.Box>
);
