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
import type { CSSProperties, ReactElement } from "react";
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

const ANY_BOUNDS = { lower: 0, upper: BOUNDS.upper };

export interface PortInputProps extends Omit<
  Input.NumericProps,
  "bounds" | "integer" | "showDragHandle" | "emptyValue"
> {
  /**
   * Whether port 0 means any port, which the operating system picks. The input then
   * shows 0 as empty, and an empty input or a typed 0 commits 0.
   */
  any?: boolean;
  /** A stored sentinel, such as 0, that the input shows as empty. */
  emptyValue?: number;
}

/** A numeric input that holds a port: a whole number from 1 to 65535. */
export const PortInput = ({
  className,
  style,
  any = false,
  emptyValue,
  ...rest
}: PortInputProps): ReactElement => (
  <Input.Numeric
    className={CSS.cls(CSS.B("port-input"), className)}
    // A form section sets the width of a numeric to its control width.
    style={{ ...style, "--pluto-control-width": "fit-content" } as CSSProperties}
    showDragHandle={false}
    bounds={any ? ANY_BOUNDS : BOUNDS}
    emptyValue={any ? 0 : emptyValue}
    integer
    {...rest}
  />
);
