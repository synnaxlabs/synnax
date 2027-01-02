// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { LinePlot } from "@synnaxlabs/pluto";
import { DataType } from "@synnaxlabs/x";

/** A visualization that a channel can open in. */
export type View = "plot" | "log" | "video";

/**
 * Returns the visualization that a channel opens in. A video view shows a video
 * channel. A log shows the samples of a virtual channel that no calculation writes, a
 * timestamp channel, and a channel whose data type a plot cannot draw. A calculated
 * channel plots like a stored one.
 */
export const of = ({
  virtual,
  calculated,
  dataType,
}: Pick<channel.Payload, "virtual" | "calculated" | "dataType">): View => {
  if (dataType.equals(DataType.VIDEO)) return "video";
  const inLog =
    dataType.equals(DataType.TIMESTAMP) ||
    (virtual && !calculated) ||
    LinePlot.UNPLOTTABLE_DATA_TYPES.some((t) => t.equals(dataType));
  return inLog ? "log" : "plot";
};
