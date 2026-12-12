// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/DescriptionField.css";

import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Channel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

const CLASS = CSS.BE("channel", "description");

export interface DescriptionInputProps extends Omit<
  Input.TextProps,
  "area" | "placeholder"
> {}

/** A text area for the description of a channel. It grows with its text to a cap. */
export const DescriptionInput = ({
  className,
  ...rest
}: DescriptionInputProps): ReactElement => (
  <Input.Text
    area
    placeholder="None"
    aria-label="Description"
    className={CSS.cls(CLASS, className)}
    {...rest}
  />
);

/** The description field of a channel form. */
export const DescriptionField = (): ReactElement => (
  <Form.Field<string> path={Channel.formPath.description} label="Description">
    {(p) => <DescriptionInput {...p} />}
  </Form.Field>
);
