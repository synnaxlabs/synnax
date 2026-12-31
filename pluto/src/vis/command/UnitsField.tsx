// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Unit } from "@/unit";

const path = deep.path<{ commandChannel: channel.Key; units: string }>();

/** UnitsField edits the unit that a person types a command in. */
export const UnitsField = (): ReactElement => {
  const { value, onChange } = Form.useField(path);
  return (
    <Unit.Field channel={value.commandChannel} settings={value} onChange={onChange} />
  );
};
