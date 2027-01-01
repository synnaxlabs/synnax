// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

export interface AutoWidthFieldProps extends Omit<
  Form.FieldProps<number | undefined>,
  "path" | "children"
> {
  path: deep.Target<number | undefined>;
  inputProps: Partial<Input.NumericProps>;
}

/** Edits a width that the symbol sets by itself until a person types one. */
export const AutoWidthField = ({
  path,
  inputProps,
  ...rest
}: AutoWidthFieldProps): ReactElement => (
  <Form.Field<number | undefined> path={path} padHelpText={false} {...rest}>
    {({ value, onChange }) => {
      const auto = value == null;
      const clear = (): void => onChange(undefined);
      return (
        <Input.Numeric
          {...inputProps}
          value={value}
          onChange={onChange}
          onClear={clear}
          // A drag with no width to start from would start at zero.
          showDragHandle={!auto}
          endContent={auto ? <Input.AutoBadge /> : inputProps.endContent}
        >
          {!auto && <Input.AutoButton onClick={clear} />}
        </Input.Numeric>
      );
    }}
  </Form.Field>
);
