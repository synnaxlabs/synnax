// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

export interface WaitingProps {
  name: string;
}

/** Stands in for a part of a Core that has not answered yet. */
export const Waiting = ({ name }: WaitingProps): ReactElement => {
  const { variant } = Synnax.useConnectionStatus();
  const failed = variant === "error";
  return (
    <Flex.Box center grow>
      <Status.Summary
        variant={failed ? "error" : "loading"}
        message={failed ? `No link to ${name}` : `Connecting to ${name}`}
      />
    </Flex.Box>
  );
};
