// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

const path = deep.path<{ size: Component.Size }>();

export const SizeField = (
  props: Partial<Form.FieldProps<Component.Size>>,
): ReactElement => (
  <Form.Field path={path.size} label="Size" padHelpText={false} {...props}>
    {selectSize}
  </Form.Field>
);

const selectSize = Component.renderProp(Select.Component.Size);
