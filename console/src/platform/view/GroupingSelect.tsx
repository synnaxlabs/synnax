// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/view/GroupingSelect.css";

import type { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

const B = "view-grouping";
const NAME_CLASS = CSS.BE(B, "name");

export interface GroupingInfo {
  name: string;
  icon: Icon.ReactElement;
}

export interface GroupingSelectProps<K extends string> {
  value: K;
  onChange: (value: K) => void;
  /** What the list can be grouped by, in order. */
  groupings: Record<K, GroupingInfo>;
  /** Shows the grouping and offers no other. */
  preview?: boolean;
}

/** Picks what an explorer groups its list by. */
export const GroupingSelect = <K extends string>({
  value,
  onChange,
  groupings,
  preview,
}: GroupingSelectProps<K>): ReactElement => (
  <Select.Simple<K>
    resourceName="grouping"
    searchHidden
    value={value}
    onChange={onChange}
    preview={preview}
    className={CSS.B(B)}
    triggerProps={{
      variant: "text",
      size: "medium",
      hideCaret: true,
      textColor: 9,
      className: CSS.BE(B, "trigger"),
      "aria-label": "Group by",
      tooltip: `Group by: ${groupings[value].name}`,
      tooltipLocation: "bottom",
    }}
  >
    {record.entries(groupings).map(([grouping, { name, icon }]) => (
      <Select.Item<K>
        key={grouping}
        itemKey={grouping}
        // A narrow toolbar hides the name in the trigger, and the menu keeps it.
        label={
          <>
            {icon}
            <span className={NAME_CLASS}>{name}</span>
          </>
        }
      >
        {icon}
        {name}
      </Select.Item>
    ))}
  </Select.Simple>
);
