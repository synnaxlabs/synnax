// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as Base } from "@synnaxlabs/lyra/tree";
import { Status } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import type { Content, ContentProps } from "@/platform/tree/item";
import { MatchGroup, useHighlight } from "@/platform/tree/search";

interface StatusRecord {
  status?: Status.IndicatorProps["status"];
}

/**
 * Returns the row of a resource that owns a status: its icon, its name, and its
 * status.
 * @param useRetrieve - Retrieves the record that holds the status.
 */
export const createStatusContent = <R extends StatusRecord>(
  useRetrieve: (query: { key: string }) => { data?: R },
): Content => {
  const StatusContent = ({ resource, icon, ...rest }: ContentProps): ReactElement => {
    const { data } = useRetrieve({ key: resource.id.key });
    const highlight = useHighlight();
    return (
      <Base.Item {...rest}>
        <Flex.Box x grow align="center">
          {icon}
          <Text.MaybeEditable
            id={List.itemNameID(rest.itemKey)}
            allowDoubleClick={false}
            value={resource.name}
            onChange
            overflow="fade"
            status={status.keepVariants(data?.status?.variant, "disabled")}
            highlight={highlight}
          />
          <MatchGroup id={resource.id} />
        </Flex.Box>
        <Status.Indicator status={data?.status} />
      </Base.Item>
    );
  };
  return StatusContent;
};
