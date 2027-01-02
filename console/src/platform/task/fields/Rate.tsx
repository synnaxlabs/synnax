// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { Numeric, type NumericProps } from "@/platform/task/fields/Numeric";

export type RateProps = NumericProps;

export const Rate = ({ inputProps, ...rest }: RateProps): ReactElement => (
  <Numeric inputProps={{ endContent: "Hz", unit: "Hz", ...inputProps }} {...rest} />
);
