// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { Breadcrumb as Base } from "@synnaxlabs/lyra/breadcrumb";
import { Select } from "@synnaxlabs/lyra/select";
import type { CrudeTimeRange } from "@synnaxlabs/x";

import { StageIcon } from "@/ranger/StageIcon";

export interface BreadcrumbProps extends Omit<Base.BreadcrumbProps, "children"> {
  timeRange?: CrudeTimeRange;
  name: string;
  showParent?: boolean;
  parent?: Pick<ranger.Payload, "name"> | null;
  /** The key of the option of a select that shows the range. */
  itemKey: ranger.Key;
}

/** The name of a range in an option of a select, before the name of its parent. */
export const Breadcrumb = ({
  timeRange,
  name,
  parent,
  showParent = true,
  itemKey,
  ...rest
}: BreadcrumbProps) => (
  <Base.Breadcrumb {...rest}>
    <Base.Segment weight={450} color={10}>
      {timeRange != null && <StageIcon timeRange={timeRange} />}
      <Select.ItemName itemKey={itemKey} weight={450} color={10}>
        {name}
      </Select.ItemName>
    </Base.Segment>
    {parent != null && showParent && (
      <Base.Segment weight={400} color={9}>
        {parent.name}
      </Base.Segment>
    )}
  </Base.Breadcrumb>
);
