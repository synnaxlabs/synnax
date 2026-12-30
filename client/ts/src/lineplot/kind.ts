// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import type { SetXChannelPayload } from "@/lineplot/actions.gen";
import type { XAxisKind } from "@/lineplot/types.gen";

/**
 * @returns the x-axis kind for an x channel of the given data type, or for no channel
 * when dataType is undefined. A timestamp channel or no channel plots against time and
 * keeps the time mode of prev, or absolute when prev is not time. Any other channel
 * plots against its values.
 */
export const xAxisKindOf = (
  dataType: DataType | undefined,
  prev?: XAxisKind,
): XAxisKind => {
  if (dataType != null && !dataType.equals(DataType.TIMESTAMP))
    return { type: "value" };
  if (prev?.type === "time") return prev;
  return { type: "time", mode: "absolute" };
};

/**
 * @returns the payload that sets the x channel of a plot to ch, or to no channel when
 * ch is undefined, with the kind that matches its data type.
 */
export const xChannelPayload = (
  ch: { key: channel.Key; dataType: DataType } | undefined,
  prev?: XAxisKind,
): SetXChannelPayload => ({
  channel: ch?.key,
  kind: xAxisKindOf(ch?.dataType, prev),
});
