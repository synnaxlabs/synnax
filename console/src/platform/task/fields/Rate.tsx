// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";

export type RateProps = Form.NumericFieldProps;

/** A rate in a row of task fields, too narrow for a message under it. */
export const Rate = ({ inputProps, ...rest }: RateProps) => (
  <Form.NumericField
    showHelpText={false}
    inputProps={{ endContent: "Hz", unit: "Hz", ...inputProps }}
    {...rest}
  />
);
