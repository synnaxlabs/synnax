// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import type { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

export type FieldProps = Form.FieldProps<location.Outer>;

/** Field picks the way that a symbol faces. */
export const Field = (props: FieldProps): ReactElement => (
  <Form.Field label="Orientation" padHelpText={false} {...props}>
    {({ value, onChange }) => (
      <Select.Buttons value={value} onChange={onChange}>
        <Select.Item itemKey="left" tooltip="Left" aria-label="Left">
          <Icon.Arrow.Left />
        </Select.Item>
        <Select.Item itemKey="top" tooltip="Top" aria-label="Top">
          <Icon.Arrow.Up />
        </Select.Item>
        <Select.Item itemKey="right" tooltip="Right" aria-label="Right">
          <Icon.Arrow.Right />
        </Select.Item>
        <Select.Item itemKey="bottom" tooltip="Bottom" aria-label="Bottom">
          <Icon.Arrow.Down />
        </Select.Item>
      </Select.Buttons>
    )}
  </Form.Field>
);
