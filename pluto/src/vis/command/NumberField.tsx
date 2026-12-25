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

/** Press is a press on Set that has not ended. */
interface Press {
  /** The value the press can send, or null while the typed text is not a number. */
  value: number | null;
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
  // A compact field shows Set only for an edit, so a repeat of the last value counts.
  const dirty = edited || draft.dirty || (compact && draft.staged);
  // A press on Set blurs the input, and a typed expression commits after the blur. The
  // button stays until the press ends, so that the click reaches it. Typed text can be
  // no number, and the target can move, so a press sends only what it began on.
  const [press, setPress] = useState<Press | null>(null);
  const showSet = !compact || dirty || press != null;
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
          const next = Number.isNaN(v) ? null : v;
          setEdited(false);
          draft.edit(next);
          setPress((prev) => (prev == null ? null : { value: next }));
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
              setPress(null);
              if (shown == null || (press != null && press.value !== shown)) return;
              if (onSend(shown) === false) return;
              draft.send();
            }}
            onClickDelay={onClickDelay}
            disabled={disabled}
            // WebKit leaves the input focused on a button press, so the typed value
            // would never commit. Blurring commits it before the click or hold sends.
            onMouseDown={() => {
              const committed = inputRef.current?.value === (shown?.toString() ?? "");
              setPress({ value: committed ? shown : null });
              inputRef.current?.blur();
            }}
            // A hold goes on off the button, so a full field keeps what it can send.
            onMouseLeave={() => compact && setPress(null)}
            onKeyDown={() => setPress(null)}
          />
        )}
      </Input.Numeric>
      {children}
    </Field>
  );
};
