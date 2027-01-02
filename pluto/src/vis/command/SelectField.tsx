// Copyright 2027 Synnax Labs, Inc.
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
import type { Draft } from "@/vis/command/useDraft";
import { Options } from "@/vis/options";

export interface SelectFieldProps extends Omit<SendFieldProps<number>, "draft"> {
  /** draft holds the key of the option that the field shows. */
  draft: Draft<string>;
  options: Options.State[];
}

const DIALOG_PROPS: Dialog.DialogProps = {
  className: CSS.BE("command-select", "dialog"),
};

/**
 * SelectField picks one of several states and sends its value to a command channel. Its
 * Set button shows only while a pick waits.
 */
export const SelectField = ({
  options,
  draft,
  onSend,
  onClickDelay,
  size,
  level,
  disabled,
  className,
  children,
  ...rest
}: SelectFieldProps): ReactElement => {
  const matched = options.find((o) => o.key === draft.value);
  return (
    <Field
      {...rest}
      dirty={draft.dirty}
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
          triggerProps={{
            size,
            level,
            className: FIELD_CONTROL_CLASS,
            // Esc drops a pick that waits, so the field shows the last command again. A
            // closed list gives the focus here, so a held Esc that closed it repeats.
            onKeyDown: (e) => {
              if (e.key !== "Escape" || e.repeat || !draft.staged) return;
              draft.edit(null);
              e.stopPropagation();
              e.preventDefault();
            },
          }}
          dialogProps={DIALOG_PROPS}
        >
          {options.map((o) => (
            <Select.Item key={o.key} itemKey={o.key}>
              {Options.optionName(o)}
            </Select.Item>
          ))}
        </Select.Simple>
        {draft.dirty && (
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
