// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import type { Input } from "@synnaxlabs/lyra/input";
import { deep, type payload } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Form as PlatformForm } from "@/platform/form";

/** A field that maps labels to values when it is a string field. */
type Enumerable =
  | { type: "string"; enumValues: payload.StringEntry[] }
  | {
      type:
        | "float"
        | "integer"
        | "unsigned"
        | "boolean"
        | "timestamp"
        | "json"
        | "uuid"
        | "bytes";
    };

export interface EnumValuesProps extends Pick<Input.ItemProps, "label"> {
  /** The path of the field. */
  path: deep.Target<Enumerable>;
}

/**
 * Maps text labels in a payload to the values of a string field. Renders nothing for
 * another kind.
 */
export const EnumValues = ({ path, label }: EnumValuesProps): ReactElement | null => {
  const type = Form.useFieldValue(deep.widen(path).type);
  if (type !== "string") return null;
  return (
    <PlatformForm.KeyValueEditor
      path={deep.variant(path, "type", type).enumValues}
      label={label}
      resourceName="mapping"
      keyField="label"
      keyPlaceholder="String (e.g. ON)"
      valuePlaceholder="String (e.g. running)"
      valueType="string"
    />
  );
};
