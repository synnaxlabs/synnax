// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Telem } from "@synnaxlabs/pluto";
import { DataType } from "@synnaxlabs/x";
import type { ReactElement } from "react";

export interface SelectDataTypeProps extends Omit<
  Telem.SelectDataTypeProps,
  "full" | "hideDataTypes" | "hideVariableDensity"
> {
  /** Whether the channel is virtual. The Core refuses a stored video channel. */
  virtual: boolean;
}

const VIRTUAL_HIDDEN_DATA_TYPES: DataType[] = [];
const STORED_HIDDEN_DATA_TYPES: DataType[] = [DataType.VIDEO];

/** Selects the data type of a channel, from those that its kind of channel can have. */
export const SelectDataType = ({
  virtual,
  ...rest
}: SelectDataTypeProps): ReactElement => (
  <Telem.SelectDataType
    {...rest}
    hideDataTypes={virtual ? VIRTUAL_HIDDEN_DATA_TYPES : STORED_HIDDEN_DATA_TYPES}
    full="x"
  />
);
