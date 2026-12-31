// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Panel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

/** A linked Core whose items cannot open now. */
export interface Away {
  /** The cluster key of the Core. */
  core: string;
  /** Why nothing of it opens now, as a person reads it. */
  reason: string;
  /** What happens next with an item that did not open. Default: nothing to add. */
  next?: string;
}

const [AwayContext, useAwayContext] = context.create<Away[]>({
  defaultValue: [],
  displayName: "CoreScope.AwayContext",
});

export { AwayContext };

/** Returns the linked Cores that cannot be reached now. */
export const useAway = (): Away[] => useAwayContext();

export interface AwayDetailProps {
  message: string;
}

/** What is missing for the person, and which Core is the reason. */
export const AwayDetail = ({ message }: AwayDetailProps): ReactElement => (
  <Status.Summary
    variant="warning"
    level="small"
    message={message}
    description={useAway()
      .map(({ reason }) => reason)
      .join(" ")}
    hideIcon
  />
);

/** Fills the pane of a tab whose Core is out of reach, and says why and what next. */
export const AwayPane = (): ReactElement => {
  const core = Panel.useTabCore();
  const away = useAway().find((a) => a.core === core);
  return (
    <Flex.Box y center gap="small">
      <Status.Summary
        variant="warning"
        message="Out of reach"
        description={away?.reason}
        center={false}
        align="center"
      />
      {away?.next != null && (
        <Text.Text level="small" color={9}>
          {away.next}
        </Text.Text>
      )}
    </Flex.Box>
  );
};

/** The one sign that a part of the project is out of reach. Its tooltip says why. */
export const AwaySign = (): ReactElement | null => {
  if (useAway().length === 0) return null;
  return (
    <Tooltip.Dialog location="bottom">
      <AwayDetail message="Some items are out of reach" />
      <Status.Indicator variant="warning" aria-label="Some items are out of reach" />
    </Tooltip.Dialog>
  );
};
