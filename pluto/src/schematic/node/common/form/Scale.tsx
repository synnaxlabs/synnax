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
import type { bounds, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

/** SCALE_BOUNDS are the least and the most scale of a node, in percent. */
export const SCALE_BOUNDS: bounds.Bounds = { lower: 5, upper: 1000 };
const SCALE_DRAG_SCALE: xy.Crude = { x: 0.75, y: 0.5 };

interface ScaleProps extends Form.FieldProps<number> {
  bounds?: bounds.Bounds;
}

export const ScaleField = ({
  bounds = SCALE_BOUNDS,
  ...props
}: ScaleProps): ReactElement => (
  <Form.Field label="Scale" align="start" padHelpText={false} {...props}>
    {({ value, onChange }) => (
      <Input.Numeric
        dragScale={SCALE_DRAG_SCALE}
        bounds={bounds}
        endContent="%"
        value={Math.round(value * 100)}
        onChange={(v) => onChange(parseFloat((v / 100).toFixed(2)))}
      />
    )}
  </Form.Field>
);
