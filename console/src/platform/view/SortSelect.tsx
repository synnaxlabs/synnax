// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { view } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { textShown } from "@/platform/view/tooltip";

type Sort = view.RangeSort | view.StatusSort | view.ChannelSort;

export interface SortSelectProps<S extends Sort> {
  /** The sorts to offer, in the order of the menu. */
  sorts: readonly S[];
  value: S;
  onChange: (value: S) => void;
  /** Whether the select only shows the sort. */
  preview: boolean;
}

interface SortInfo {
  name: string;
  icon: Icon.ReactElement;
}

const SORTS: Record<Sort, SortInfo> = {
  severity: { name: "Severity", icon: <Icon.Warning /> },
  newest: { name: "Newest first", icon: <Icon.Arrow.Down /> },
  oldest: { name: "Oldest first", icon: <Icon.Arrow.Up /> },
  largest: { name: "Largest first", icon: <Icon.Arrow.Down /> },
  name: { name: "Name", icon: <Icon.Text /> },
};

const NAME_CLASS = CSS.BE("view", "sort-name");

/** Selects the order of the records that a view lists. */
export const SortSelect = <S extends Sort>({
  sorts,
  value,
  onChange,
  preview,
}: SortSelectProps<S>): ReactElement => (
  <Select.Simple<S>
    resourceName="order"
    searchHidden
    value={value}
    onChange={onChange}
    preview={preview}
    className={CSS.BE("view", "sort")}
    triggerProps={{
      variant: "text",
      size: "medium",
      hideCaret: true,
      textColor: 9,
      className: CSS.BE("view", "sort-trigger"),
      tooltip: SORTS[value].name,
      tooltipLocation: "bottom",
      hideTooltip: textShown(NAME_CLASS),
    }}
  >
    {sorts.map((sort) => (
      <Select.Item<S>
        key={sort}
        itemKey={sort}
        // A narrow toolbar hides the name in the trigger, and the menu keeps it.
        label={
          <>
            {SORTS[sort].icon}
            <span className={NAME_CLASS}>{SORTS[sort].name}</span>
          </>
        }
      >
        {SORTS[sort].icon}
        {SORTS[sort].name}
      </Select.Item>
    ))}
  </Select.Simple>
);
