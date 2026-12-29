// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/problem/Reason.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import type { Cause, Kind } from "@/schematic/problem/resolve";

/** The icon of each kind of cause. The badge of a symbol shares the first two. */
export const ICONS: Record<Kind, Icon.FC> = {
  stale: Icon.TimeOutline,
  missing: Icon.QuestionMark,
  failed: Icon.Warning,
  setup: Icon.Settings,
};

export interface ReasonProps {
  cause: Cause;
  /** The key of the symbol, or of the line, to give the reason for. */
  nodeKey: string;
}

/** Tells why a symbol or a line has no good data, and what to do. */
export const Reason = ({
  cause: { kind, source, message, description, symbols },
  nodeKey,
}: ReasonProps): ReactElement => {
  const Glyph = ICONS[kind];
  const via = symbols.find(({ key }) => key === nodeKey)?.via;
  return (
    <Flex.Box y gap="tiny" className={CSS.B("schematic-problem-reason")}>
      <Text.Text level="small" weight={500} status="warning">
        <Glyph />
        {source ?? message}
      </Text.Text>
      {source != null && (
        <Text.Text level="small" color={11}>
          {message}
        </Text.Text>
      )}
      {description !== "" && (
        <Status.Description level="small" color={9}>
          {description}
        </Status.Description>
      )}
      {via != null && (
        <Text.Text level="small" color={9}>
          {via}
        </Text.Text>
      )}
    </Flex.Box>
  );
};
