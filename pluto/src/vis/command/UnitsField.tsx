// Copyright 2027 Synnax Labs, Inc.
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

/** UnitsField edits the unit of a command. */
export const UnitsField = (
  props: Pick<Unit.FieldProps<Unit.Settings>, "optional">,
): ReactElement => {
  const { value, onChange } = Form.useField(path);
  return (
    <Unit.Field
      {...props}
      channel={value.commandChannel}
      settings={value}
      onChange={onChange}
    />
  );
};
