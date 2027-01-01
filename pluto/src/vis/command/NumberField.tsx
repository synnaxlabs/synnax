// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Input } from "@synnaxlabs/lyra/input";
import { type ReactElement, useRef, useState } from "react";

import { CSS } from "@/css";
import {
  Field,
  FIELD_CONTROL_CLASS,
  type SendFieldProps,
  SetButton,
} from "@/vis/command/Field";
import { Readout } from "@/vis/readout";

export interface NumberFieldProps extends SendFieldProps<number> {
  units?: string;
  /** step shows a button on each side that changes the number by this much. */
  step?: number;
}

const DIGITS = CSS.variable("command-field-digits");

/** Press is a press on Set that has not ended. */
interface Press {
  /** The value the press can send, or null while the typed text is not a number. */
  value: number | null;
}

// Drops binary float error, such as in 0.1 + 0.2. An integer has none, and a trim would
// drop its digits past the twelfth.
const addStep = (value: number, step: number): number => {
  const sum = value + step;
  return Number.isInteger(sum) ? sum : Number(sum.toPrecision(12));
};

interface StepButtonProps extends Pick<
  Button.ButtonProps,
  "size" | "level" | "disabled" | "onClick"
> {
  /** step is negative for the button that lowers the number. */
  step: number;
}

const StepButton = ({ step, ...rest }: StepButtonProps): ReactElement => {
  const size = Math.abs(step);
  return (
    <Button.Button
      {...rest}
      variant="filled"
      className={CSS.BE("command-field", "step")}
      aria-label={step < 0 ? `Decrease by ${size}` : `Increase by ${size}`}
    >
      {step < 0 ? "\u2212" : "+"}
      <span className={CSS.BE("command-field", "step-size")}>{size}</span>
    </Button.Button>
  );
};

/**
 * NumberField edits a number and sends it to a command channel. Its Set button shows
 * only while an edit waits.
 */
export const NumberField = ({
  draft,
  units,
  step,
  onSend,
  onClickDelay,
  size,
  level,
  disabled,
  children,
  ...rest
}: NumberFieldProps): ReactElement => {
  const shown = draft.value;
  // A press on Set blurs the input, and a typed expression commits after the blur. The
  // button stays until the press ends, so that the click reaches it. Typed text can be
  // no number, and the target can move, so a press sends only what it began on.
  const [press, setPress] = useState<Press | null>(null);
  const showSet = draft.dirty || press != null;
  // A step has no clear start while a typed number waits, but steps add up.
  const [stepped, setStepped] = useState(false);
  const typed = draft.typing || (draft.staged && !stepped);
  const inputRef = useRef<HTMLInputElement>(null);
  // Null drops the edit, and a press on Set that began on it then sends nothing.
  const stage = (value: number | null): void => {
    draft.edit(value);
    setPress((prev) => (prev == null ? null : { value }));
  };
  const stepButton = (by: number): ReactElement => (
    <StepButton
      step={by}
      size={size}
      level={level}
      disabled={disabled || shown == null || typed}
      onClick={() => {
        if (shown == null) return;
        setStepped(true);
        draft.edit(addStep(shown, by));
      }}
    />
  );
  return (
    <Field
      {...rest}
      dirty={draft.dirty}
      disabled={disabled}
      before={step != null && stepButton(-step)}
      after={step != null && stepButton(step)}
    >
      <Input.Numeric
        ref={inputRef}
        size={size}
        level={level}
        className={FIELD_CONTROL_CLASS}
        style={{ [DIGITS]: shown?.toString().length }}
        value={shown ?? NaN}
        emptyValue={NaN}
        onChange={(v) => {
          setStepped(false);
          stage(Number.isNaN(v) ? null : v);
        }}
        onInput={() => draft.setTyping(true)}
        onBlur={() => draft.setTyping(false)}
        // Esc drops an edit that waits, so the field shows the last command again.
        onKeyDown={(e) => {
          if (e.key === "Escape") stage(null);
        }}
        placeholder={Readout.PLACEHOLDER}
        showDragHandle={false}
        selectOnFocus
        // The units give their room to the Set button.
        endContent={units !== "" && !showSet ? units : undefined}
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
            // A hold goes on off the button. It still sends only what it began on while
            // an edit keeps the button.
            onMouseLeave={() => {
              if (!draft.staged) setPress(null);
            }}
            onKeyDown={() => setPress(null)}
          />
        )}
      </Input.Numeric>
      {children}
    </Field>
  );
};
