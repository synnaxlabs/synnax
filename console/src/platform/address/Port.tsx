// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/address/Port.css";

import { Input } from "@synnaxlabs/lyra/input";
import { math } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import * as z from "zod";

import { CSS } from "@/platform/css";

const BOUNDS = { lower: 1, upper: math.MAX_UINT16 };

const RANGE_MESSAGE = `Port must be between ${BOUNDS.lower} and ${BOUNDS.upper}`;

/** A required TCP or UDP port. */
export const portZ = z.coerce
  .number({ error: "Port is required" })
  .int("Port must be a whole number")
  .min(BOUNDS.lower, RANGE_MESSAGE)
  .max(BOUNDS.upper, RANGE_MESSAGE);

export interface PortInputProps extends Omit<
  Input.NumericProps,
  "bounds" | "integer" | "showDragHandle"
> {}

/**
 * A numeric input that holds a port: a whole number from 1 to 65535. A typed
 * `emptyValue` commits as is, as an empty input does, and is not clamped.
 */
export const PortInput = ({
  className,
  emptyValue,
  ...rest
}: PortInputProps): ReactElement => (
  <Input.Numeric
    className={CSS.cls(CSS.B("port-input"), className)}
    showDragHandle={false}
    bounds={
      emptyValue == null
        ? BOUNDS
        : { lower: Math.min(emptyValue, BOUNDS.lower), upper: BOUNDS.upper }
    }
    emptyValue={emptyValue}
    integer
    {...rest}
  />
);
