// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { control } from "@synnaxlabs/x";

import type { Holder } from "@/telem/control/parts/store";

/** @returns whether a plain take cannot get a part from its holder. */
export const isLocked = (holder: Holder | null): boolean =>
  holder != null && !holder.mine && holder.authority >= control.ABSOLUTE_AUTHORITY - 1;

/** @returns the sentence that says who has control of a part. */
export const describe = (holder: Holder | null, lost: boolean = false): string => {
  if (holder == null) return "Nobody has control.";
  const { mine, name, absolute } = holder;
  if (lost && !mine) return `${name} took control from you.`;
  return `${mine ? "You have" : `${name} has`} ${absolute ? "absolute " : ""}control.`;
};

/** @returns the sentence that says what a click on the icon of a part does. */
export const describeClick = (holder: Holder | null): string => {
  if (holder?.mine === true) return "Click to return control.";
  if (!isLocked(holder)) return "Click to take control.";
  if (holder?.absolute === true) return "It can\u2019t be taken.";
  return "Only absolute control can take it.";
};
