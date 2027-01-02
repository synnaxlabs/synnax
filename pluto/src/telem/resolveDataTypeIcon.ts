// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { type CrudeDataType, DataType } from "@synnaxlabs/x";

export const resolveDataTypeIcon = (crude: CrudeDataType): Icon.FC | undefined => {
  const d = new DataType(crude);
  if (d.equals(DataType.BOOLEAN)) return Icon.Boolean;
  if (d.equals(DataType.JSON)) return Icon.JSON;
  if (d.equals(DataType.BYTES)) return Icon.Bytes;
  if (d.equals(DataType.VIDEO)) return Icon.Video;
  if (d.isInteger) return Icon.Binary;
  if (d.isFloat) return Icon.Decimal;
  if (d.equals(DataType.STRING)) return Icon.String;
  if (d.equals(DataType.UUID)) return Icon.UUID;
  if (d.equals(DataType.TIMESTAMP)) return Icon.Time;
  return undefined;
};
