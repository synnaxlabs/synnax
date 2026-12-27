// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/linked/Waiting.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Connection } from "@/platform/connection";
import { CSS } from "@/platform/css";

export interface WaitingProps {
  name: string;
}

interface StateProps extends WaitingProps {
  description?: string;
}

const useFailed = (): boolean => Synnax.useConnectionStatus().variant === "error";

const State = ({ name, description }: StateProps): ReactElement => {
  const failed = useFailed();
  return (
    <Status.Summary
      variant={failed ? "error" : "loading"}
      message={failed ? `No link to ${name}` : `Connecting to ${name}`}
      description={failed ? description : undefined}
    />
  );
};

/** Stands in for the group of a Core that has not answered yet. */
export const WaitingGroup = ({ name }: WaitingProps): ReactElement => (
  <div className={CSS.B("core-waiting-group")}>
    <State name={name} />
  </div>
);

/** Stands in for the panels of a Core that has not answered yet. */
export const Waiting = ({ name }: WaitingProps): ReactElement => {
  const failed = useFailed();
  return (
    <Flex.Box center grow className={CSS.B("core-waiting")}>
      <Flex.Box y align="center" gap="large">
        <State
          name={name}
          description={`${name} does not answer. The Console keeps trying, and opens the panels when ${name} is back.`}
        />
        {failed && <Connection.Retry variant="outlined" />}
      </Flex.Box>
    </Flex.Box>
  );
};
