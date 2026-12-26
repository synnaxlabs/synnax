// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { Channel } from "@/channel";
import { Form } from "@/schematic/node/common/form";
import type { ColorFallbacks, FormProps } from "@/schematic/node/spec";
import { Command } from "@/vis/command";

export const colorFallbacks = {
  fillColor: Form.primaryFallback,
} satisfies ColorFallbacks;

// The channels of variable density, which read as text.
const VARIABLE_CHANNELS: Channel.ListQuery = {
  where: { dataType: { in: [DataType.STRING, DataType.JSON, DataType.BYTES] } },
};

export const InputForm = (props: FormProps): ReactElement => (
  <Form.Command
    {...props}
    stateSection={<Command.StateSection query={VARIABLE_CHANNELS} />}
  />
);
