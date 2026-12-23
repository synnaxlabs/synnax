// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/value/LocationField.css";

import { Form } from "@synnaxlabs/lyra/form";
import { Select } from "@synnaxlabs/lyra/select";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";

const NAMES: Record<string, location.XY> = {
  "Top left": location.TOP_LEFT,
  Top: location.TOP_CENTER,
  "Top right": location.TOP_RIGHT,
  Left: location.CENTER_LEFT,
  Center: location.CENTER,
  Right: location.CENTER_RIGHT,
  "Bottom left": location.BOTTOM_LEFT,
  Bottom: location.BOTTOM_CENTER,
  "Bottom right": location.BOTTOM_RIGHT,
};

export type LocationFieldProps = Form.FieldProps<location.XY>;

/** LocationField picks one of nine places in a box for its value. */
export const LocationField = (props: LocationFieldProps): ReactElement => (
  <Form.Field<location.XY> label="Position" padHelpText={false} {...props}>
    {({ value, onChange }) => (
      <Select.Buttons
        className={CSS.B("value-location")}
        value={Object.keys(NAMES).find((name) => location.xyEquals(NAMES[name], value))}
        onChange={(name: string) => onChange(NAMES[name])}
      >
        {Object.keys(NAMES).map((name) => (
          <Select.Item
            key={name}
            itemKey={name}
            tooltip={name}
            aria-label={name}
            className={CSS.BE("value-location", "spot")}
          >
            <span className={CSS.BE("value-location", "mark")} />
          </Select.Item>
        ))}
      </Select.Buttons>
    )}
  </Form.Field>
);
