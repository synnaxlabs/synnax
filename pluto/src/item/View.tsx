// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/item/View.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import type { deep } from "@synnaxlabs/x";
import { type KeyboardEvent, type ReactElement, type ReactNode, useId } from "react";

import { CSS } from "@/css";

/** The label of a control in a {@link View}, as wide as the label column. */
export const Label = ({ className, ...rest }: Input.LabelProps): ReactElement => (
  <Input.Label className={CSS.cls(CSS.BE("item-view", "label"), className)} {...rest} />
);

export interface FieldProps extends Pick<Input.LabelProps, "required"> {
  label: string;
  /** The ID of the label, for the control that it names. */
  labelID?: string;
  children: ReactNode;
}

/** A control with its label in the label column of a {@link View}. */
export const Field = ({
  label,
  labelID,
  required,
  children,
}: FieldProps): ReactElement => (
  <Flex.Box x gap="small" align="start">
    <Label id={labelID} required={required}>
      {label}
    </Label>
    {children}
  </Flex.Box>
);

export interface NameFieldProps {
  /** The path of the name in the enclosing form. */
  path: deep.Target<string>;
  /** Called on Enter. */
  onEnter?: () => void;
}

/** The name of the item. It takes the focus when the view opens. */
export const NameField = ({ path, onEnter }: NameFieldProps): ReactElement => {
  const id = useId();
  const required = Form.useFieldState<string>(path)?.required ?? false;
  return (
    <Field label="Name" labelID={id} required={required}>
      <Form.Field<string> path={path} showLabel={false} padHelpText={false} grow>
        {(p) => (
          <Input.Text
            {...p}
            aria-labelledby={id}
            size="small"
            autoFocus
            onKeyDown={(e: KeyboardEvent) => {
              if (e.key !== "Enter" || onEnter == null) return;
              e.preventDefault();
              onEnter();
            }}
          />
        )}
      </Form.Field>
    </Field>
  );
};

export interface ViewProps {
  /** Shown above the fields. */
  note?: string;
  /** Shown at the trailing edge, under a hairline across the view. */
  footer?: ReactNode;
  children: ReactNode;
}

/**
 * The fields of a shared item, such as a named color, as a view of the picker that
 * creates or edits it. The labels share one column.
 */
export const View = ({ note, footer, children }: ViewProps): ReactElement => (
  <Flex.Box y gap="medium" className={CSS.B("item-view")}>
    {note != null && (
      <Text.Text level="small" color={9}>
        {note}
      </Text.Text>
    )}
    {children}
    {footer != null && (
      <Flex.Box x justify="end" className={CSS.BE("item-view", "footer")}>
        {footer}
      </Flex.Box>
    )}
  </Flex.Box>
);
