// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/command/Search.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { runtime } from "@synnaxlabs/x";
import {
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactElement,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";

/**
 * @returns the text of each chord that a key press stands for, best match first. The
 * provider tries each one, so Shift+1 matches both "Shift+!" and "Shift+1".
 */
export const pressedKeys = (e: KeyboardEvent, os: runtime.OS | undefined): string[] =>
  Shortcut.eventChords(e, os).map((chord) => Shortcut.format([chord]));

/** @returns whether a binding, as text, is one of the chords of a press. */
export const pressMatches = (bindings: string[], pressed: string[]): boolean =>
  bindings.some((text) => pressed.includes(text));

/**
 * @returns the first text of a press that a binding uses, as the provider runs the
 * first chord that has a command, else the first text.
 */
export const pickKeys = (pressed: string[], bindings: string[]): string | undefined =>
  pressed.find((text) => bindings.includes(text)) ?? pressed[0];

export interface SearchProps {
  term: string;
  onTermChange: (term: string) => void;
  /** The text of each chord of the pressed keys, from {@link pressedKeys}. */
  keys: string[] | null;
  onKeysChange: (keys: string[] | null) => void;
  /** The bindings that the search covers, as text, which pick the keys it shows. */
  bindings: string[];
  recording: boolean;
  onRecordingChange: (recording: boolean) => void;
  autoFocus?: boolean;
  size?: "medium" | "large" | "huge";
}

/** A field that searches shortcuts by name, or by keys after its keyboard button. */
export const Search = ({
  term,
  onTermChange,
  keys,
  onKeysChange,
  bindings,
  recording,
  onRecordingChange,
  autoFocus = false,
  size = "large",
}: SearchProps): ReactElement => {
  const { os } = Shortcut.useContext();
  const ref = useRef<HTMLInputElement>(null);
  const handleKeyDown = (e: ReactKeyboardEvent<HTMLInputElement>): void => {
    if (!recording) return;
    if (["Shift", "Control", "Alt", "Meta"].includes(e.key)) return;
    e.preventDefault();
    e.stopPropagation();
    if (e.key === "Escape") {
      onRecordingChange(false);
      return;
    }
    const pressed = pressedKeys(e.nativeEvent, os);
    if (pressed.length > 0) onKeysChange(pressed);
  };
  const shown = keys == null ? undefined : pickKeys(keys, bindings);
  const placeholder = recording ? "Press keys" : "Search shortcuts";
  const toggleName = recording ? "Search by name" : "Search by pressed keys";
  return (
    <Flex.Box x align="center" className={CSS.B("shortcut-search")}>
      <Icon.Search />
      {recording && shown != null ? (
        <Flex.Box
          x
          grow
          align="center"
          className={CSS.BE("shortcut-search", "recorded")}
        >
          <Shortcut.Text binding={Shortcut.parse(shown)} level="small" el="span" />
        </Flex.Box>
      ) : null}
      <Input.Text
        ref={ref}
        value={recording ? "" : term}
        onChange={onTermChange}
        placeholder={recording && shown != null ? "" : placeholder}
        size={size}
        variant="text"
        flush
        full="x"
        onKeyDown={handleKeyDown}
        autoComplete="off"
        autoFocus={autoFocus}
      />
      <Button.Toggle
        value={recording}
        onChange={(v) => {
          onRecordingChange(v);
          if (!v) onKeysChange(null);
          ref.current?.focus();
        }}
        size="small"
        variant="text"
        tooltip={toggleName}
        aria-label={toggleName}
      >
        <Icon.Keyboard.Command />
      </Button.Toggle>
    </Flex.Box>
  );
};

/** @returns the state of a {@link Search} and a function that clears it. */
export const useSearch = () => {
  const [term, setTerm] = useState("");
  const [keys, setKeys] = useState<string[] | null>(null);
  const [recording, setRecording] = useState(false);
  const clear = () => {
    setTerm("");
    setKeys(null);
    setRecording(false);
  };
  return {
    clear,
    props: {
      term,
      onTermChange: setTerm,
      keys: recording ? keys : null,
      onKeysChange: setKeys,
      recording,
      onRecordingChange: setRecording,
    },
  };
};
