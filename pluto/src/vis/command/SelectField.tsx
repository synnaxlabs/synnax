// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/command/SelectField.css";

import type { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Select } from "@synnaxlabs/lyra/select";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import {
  Field,
  FIELD_CONTROL_CLASS,
  type SendFieldProps,
  SetButton,
} from "@/vis/command/Field";
import { useDraft } from "@/vis/command/useDraft";
import { Options } from "@/vis/options";

export interface SelectFieldProps extends SendFieldProps<number> {
  options: Options.State[];
  /** value is the key of the last sent option, or null when none is known. */
  value?: string | null;
}

const DIALOG_PROPS: Dialog.DialogProps = {
  className: CSS.BE("command-select", "dialog"),
};

/** SelectField picks one of several states and sends its value to a command channel. */
export const SelectField = ({
  options,
  value = null,
  onSend,
  onClickDelay,
  size,
  level,
  disabled,
  compact = false,
  className,
  children,
  ...rest
}: SelectFieldProps): ReactElement => {
  const draft = useDraft(value);
  const matched = options.find((o) => o.key === draft.value);
  // A compact field shows Set only for an edit, so a repeat of the last option counts.
  const dirty = draft.dirty || (compact && draft.staged);
  return (
    <Field
      {...rest}
      dirty={dirty}
      disabled={disabled}
      className={CSS.cls(CSS.B("command-select"), className)}
    >
      <Flex.Box x pack size={size}>
        <Select.Simple<string>
          value={draft.value ?? undefined}
          onChange={draft.edit}
          onReselect={draft.edit}
          disabled={disabled}
          resourceName="option"
          className={CSS.BE("command-select", "frame")}
          triggerProps={{ size, level, className: FIELD_CONTROL_CLASS }}
          dialogProps={DIALOG_PROPS}
        >
          {options.map((o) => (
            <Select.Item key={o.key} itemKey={o.key}>
              {Options.optionName(o)}
            </Select.Item>
          ))}
        </Select.Simple>
        {(!compact || dirty) && (
          <SetButton
            size={size}
            level={level}
            onClick={() => {
              if (matched == null || onSend(matched.value) === false) return;
              draft.send();
            }}
            onClickDelay={onClickDelay}
            disabled={disabled}
          />
        )}
      </Flex.Box>
      {children}
    </Field>
  );
};
