// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/suggestions/FindInput.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import {
  type KeyboardEvent,
  type MouseEvent,
  type ReactElement,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";
import { List, move, Option } from "@/platform/suggestions/Suggestions";

/** A thing that the person can pick. */
export interface Found {
  /** What names it. Typed text filters the list by the start of the name. */
  name: string;
  /** What tells it apart from others, shown muted after the name. */
  detail?: string;
  onChoose: () => void;
}

/** A line over the options that tells why the list can lack some. */
export type Note = Pick<Status.Status, "variant" | "message" | "description">;

export interface FindInputProps
  extends Input.Control<string>, Pick<Input.TextProps, "placeholder" | "autoFocus"> {
  /** Names the button that looks, such as "Find ports". */
  findLabel: string;
  /** Names the list for assistive technology. */
  listLabel: string;
  /** Why nothing can be found now, or null when it can. */
  blocked: string | null;
  loading: boolean;
  found: Found[];
  notes: Note[];
  /** Looks again. Runs each time the list opens. */
  onFind: () => void;
  /** Whether the person can only pick a value, not type one. */
  pickOnly?: boolean;
}

/**
 * A text input with a button that looks for values and lists them under the input. The
 * person types a value, or picks one with the mouse or the keyboard.
 */
export const FindInput = ({
  value,
  onChange,
  placeholder,
  autoFocus,
  findLabel,
  listLabel,
  blocked,
  loading,
  found,
  notes,
  onFind,
  pickOnly = false,
}: FindInputProps): ReactElement => {
  const [open, setOpen] = useState(false);
  // The text typed since the list opened. The list shows everything until then.
  const [typed, setTyped] = useState<string | null>(null);
  const [active, setActive] = useState(-1);
  const ref = useRef<HTMLInputElement>(null);
  const prefix = typed?.toLowerCase() ?? "";
  const options = found.filter(({ name }) => name.toLowerCase().startsWith(prefix));
  const show = (): void => {
    if (blocked != null) return;
    setOpen(true);
    setTyped(null);
    setActive(-1);
    onFind();
  };
  const close = (): void => {
    setOpen(false);
    setActive(-1);
  };
  const choose = ({ onChoose }: Found): void => {
    onChoose();
    close();
  };
  const handleChange = (text: string): void => {
    onChange(text);
    setActive(-1);
    if (open) setTyped(text);
  };
  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement>): void => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (!open) return show();
      const { key } = e;
      setActive((a) => move(a, options.length, key));
    } else if (e.key === "Enter" && open && options[active] != null) {
      e.preventDefault();
      e.stopPropagation();
      choose(options[active]);
    } else if (e.key === "Escape" && open) {
      // The list closes first, so the dialog stays open.
      e.preventDefault();
      e.stopPropagation();
      close();
    }
  };
  return (
    <div className={CSS.B("find-input")}>
      <Input.Text
        ref={ref}
        value={value}
        onChange={handleChange}
        placeholder={placeholder}
        autoFocus={autoFocus}
        readOnly={pickOnly}
        disabled={pickOnly && blocked != null}
        spellCheck={false}
        grow
        onClick={() => {
          if (pickOnly && !open) show();
        }}
        onBlur={close}
        onKeyDown={handleKeyDown}
      >
        <Button.Button
          variant="outlined"
          tooltip={blocked ?? findLabel}
          aria-label={findLabel}
          disabled={blocked != null}
          status={loading ? "loading" : undefined}
          onMouseDown={(e: MouseEvent) => e.preventDefault()}
          onClick={() => {
            ref.current?.focus();
            show();
          }}
        >
          <Icon.Search />
        </Button.Button>
      </Input.Text>
      {open && notes.length + options.length > 0 && (
        <List aria-label={listLabel} className={CSS.BE("find-input", "list")}>
          {/* Two notes or options can have the same text, so only the index is unique. */}
          {notes.map(({ variant, message, description }, i) => (
            <div key={i} className={CSS.BE("find-input", "note")}>
              <Status.Summary
                variant={variant}
                message={message}
                description={description}
                level="small"
                center={false}
              />
            </div>
          ))}
          {options.map((option, index) => (
            <Option
              key={index}
              active={index === active}
              onChoose={() => choose(option)}
            >
              <Text.Text el="span">{option.name}</Text.Text>
              {option.detail != null && option.detail !== "" && (
                <Text.Text el="span" level="small" color={9} overflow="fade">
                  {option.detail}
                </Text.Text>
              )}
            </Option>
          ))}
        </List>
      )}
    </div>
  );
};
