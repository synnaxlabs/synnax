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
import { UnsupportedError } from "@/errors";

/** @throws {UnsupportedError} if the data type of the channel is not video. */
export const checkType = (key: channel.Key, dataType: DataType): void => {
  if (!dataType.equals(DataType.VIDEO))
    throw new UnsupportedError(
      `channel ${key} holds ${dataType.toString()}, not video`,
    );
};
