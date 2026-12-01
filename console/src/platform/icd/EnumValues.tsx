// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import type { Input } from "@synnaxlabs/lyra/input";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Form as PlatformForm } from "@/platform/form";

export interface EnumValuesProps extends Pick<Input.ItemProps, "label"> {
  /** The path of the field. */
  path: deep.Path<icd.StringJSONField>;
}

/** Maps text labels in a payload to the values of a string field. */
export const EnumValues = ({ path, label }: EnumValuesProps): ReactElement => (
  <PlatformForm.KeyValueEditor
    path={path.enumValues}
    label={label}
    resourceName="mapping"
    keyField="label"
    keyPlaceholder="String (e.g. ON)"
    valuePlaceholder="String (e.g. running)"
    valueType="string"
  />
);
