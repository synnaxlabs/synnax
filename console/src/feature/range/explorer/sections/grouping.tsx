// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { useState } from "react";

import type { View } from "@/platform/view";

export type Grouping = "day" | "core";

export const GROUPINGS: Record<Grouping, View.GroupingInfo> = {
  day: { name: "Day", icon: <Icon.Calendar /> },
  core: { name: "Core", icon: <Icon.Core /> },
};

// Stand-in of the prototype for a field on the stored view, as channel views have one.
const STORAGE_KEY = "prototype_range_grouping";

/** @returns what the user groups the ranges by, and its setter. */
export const useGrouping = (): [Grouping, (next: Grouping) => void] => {
  const [grouping, setGrouping] = useState<Grouping>(() =>
    localStorage.getItem(STORAGE_KEY) === "core" ? "core" : "day",
  );
  return [
    grouping,
    (next) => {
      localStorage.setItem(STORAGE_KEY, next);
      setGrouping(next);
    },
  ];
};
