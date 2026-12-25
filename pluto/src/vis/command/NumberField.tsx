// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Input } from "@synnaxlabs/lyra/input";
import { type ReactElement, useRef, useState } from "react";

import {
  Field,
  FIELD_CONTROL_CLASS,
  type SendFieldProps,
  SetButton,
} from "@/vis/command/Field";
import { useDraft } from "@/vis/command/useDraft";

export interface NumberFieldProps extends SendFieldProps<number> {
  /** value is the last commanded value, or null when none is known. */
  value?: number | null;
  units?: string;
}

/** NumberField edits a number and sends it to a command channel. */
export const NumberField = ({
  value = null,
  units,
  onSend,
  onClickDelay,
  size,
  level,
  disabled,
  compact = false,
  children,
  ...rest
}: NumberFieldProps): ReactElement => {
  const draft = useDraft(value);
  const shown = draft.value;
  // Numeric reports a value only on Enter or blur, so a keystroke marks the field
  // edited until then.
  const [edited, setEdited] = useState(false);
  const dirty = edited || draft.dirty;
  // A press on Set blurs the input, and a typed expression commits after the blur. The
  // button stays until the press ends, so that the click reaches it.
  const [pressed, setPressed] = useState(false);
  const showSet = !compact || dirty || draft.staged || pressed;
  // A compact field has no room for its units beside the Set button.
  const showUnits = units !== "" && !(compact && showSet);
  const inputRef = useRef<HTMLInputElement>(null);
  return (
    <Field {...rest} dirty={dirty} disabled={disabled}>
      <Input.Numeric
        ref={inputRef}
        size={size}
        level={level}
        className={FIELD_CONTROL_CLASS}
        value={shown ?? NaN}
        emptyValue={NaN}
        onChange={(v) => {
          setEdited(false);
          draft.edit(Number.isNaN(v) ? null : v);
        }}
        onInput={() => setEdited(true)}
        onBlur={() => setEdited(false)}
        showDragHandle={false}
        selectOnFocus
        endContent={showUnits ? units : undefined}
        borderWidth={1}
        disabled={disabled}
      >
        {showSet && (
          <SetButton
            size={size}
            level={level}
            onClick={() => {
              setPressed(false);
              if (shown == null || onSend(shown) === false) return;
              draft.send();
            }}
            onClickDelay={onClickDelay}
            disabled={disabled}
            // WebKit leaves the input focused on a button press, so the typed value
            // would never commit. Blurring commits it before the click or hold sends.
            onMouseDown={() => {
              setPressed(true);
              inputRef.current?.blur();
            }}
            onMouseLeave={() => setPressed(false)}
          />
        )}
      </Input.Numeric>
      {children}
    </Field>
  );
};
