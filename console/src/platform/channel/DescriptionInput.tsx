// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/DescriptionInput.css";

import { Input } from "@synnaxlabs/lyra/input";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

const CLASS = CSS.BE("channel", "description");

export interface DescriptionInputProps extends Omit<Input.TextProps, "area"> {}

/** A text area for the description of a channel. It grows with its text to a cap. */
export const DescriptionInput = ({
  className,
  ...rest
}: DescriptionInputProps): ReactElement => (
  <Input.Text
    area
    variant="text"
    placeholder="Add a description"
    aria-label="Description"
    className={CSS.cls(CLASS, className)}
    {...rest}
  />
);
