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
import {
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";

export interface SearchProps {
  term: string;
  onTermChange: (term: string) => void;
  keys: string | null;
  onKeysChange: (keys: string | null) => void;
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
  recording,
  onRecordingChange,
  autoFocus = false,
  size = "large",
}: SearchProps): ReactElement => {
  const { os } = Shortcut.useContext();
  const ref = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (autoFocus) ref.current?.focus();
  }, [autoFocus]);
  const handleKeyDown = (e: ReactKeyboardEvent<HTMLInputElement>): void => {
    if (!recording) return;
    if (["Shift", "Control", "Alt", "Meta"].includes(e.key)) return;
    e.preventDefault();
    e.stopPropagation();
    if (e.key === "Escape") {
      onRecordingChange(false);
      return;
    }
    const [chord] = Shortcut.eventChords(e.nativeEvent, os);
    if (chord != null) onKeysChange(Shortcut.format([chord]));
  };
  const placeholder = recording ? "Press keys" : "Search shortcuts";
  const toggleName = recording ? "Search by name" : "Search by pressed keys";
  return (
    <Flex.Box x align="center" className={CSS.B("shortcut-search")}>
      <Icon.Search />
      {recording && keys != null ? (
        <Flex.Box
          x
          grow
          align="center"
          className={CSS.BE("shortcut-search", "recorded")}
        >
          <Shortcut.Text binding={Shortcut.parse(keys)} level="small" el="span" />
        </Flex.Box>
      ) : null}
      <Input.Text
        ref={ref}
        value={recording ? "" : term}
        onChange={onTermChange}
        placeholder={recording && keys != null ? "" : placeholder}
        size={size}
        variant="text"
        flush
        full="x"
        onKeyDown={handleKeyDown}
        autoComplete="off"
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
  const [keys, setKeys] = useState<string | null>(null);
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
