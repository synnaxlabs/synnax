// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/Search.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/lyra/text";
import { search } from "@synnaxlabs/x";
import {
  type ClipboardEvent,
  type KeyboardEvent,
  type PropsWithChildren,
  type ReactElement,
  useRef,
} from "react";

import { CSS } from "@/platform/css";

const B = "channel-search";

const SEARCH_ICON = <Icon.Search color={9} />;

/** @returns the text as a search. A copied list has one name on each line. */
const fromPaste = (text: string): string =>
  text
    .split(/[\r\n\t,]+/)
    .map((name) => name.trim())
    .filter((name) => name !== "")
    .join(", ");

/** Props for {@link Search}. */
export interface SearchProps extends PropsWithChildren {
  term: string;
  onTermChange: (term: string) => void;
  /** The terms of a list that match nothing. */
  missing: string[];
  /** Takes what the search found. */
  onEnter?: () => void;
}

/**
 * Searches a tree of channels by a word, a pattern, or a pasted list, and names the
 * terms that match nothing. The children go beside the field.
 */
export const Search = ({
  term,
  onTermChange,
  missing,
  onEnter,
  children,
}: SearchProps): ReactElement => {
  const inputRef = useRef<HTMLInputElement>(null);
  const clear = (): void => {
    onTermChange("");
    inputRef.current?.focus();
  };
  const handleKeyDown = (e: KeyboardEvent): void => {
    if (search.isBlank(term)) return;
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      clear();
    } else if (onEnter != null && e.key === "Enter" && !e.metaKey && !e.ctrlKey) {
      e.preventDefault();
      onEnter();
      inputRef.current?.select();
    }
  };
  const handlePaste = (e: ClipboardEvent): void => {
    const text = e.clipboardData.getData("text").trim();
    if (!/[\r\n\t]/.test(text)) return;
    e.preventDefault();
    onTermChange(fromPaste(text));
  };
  return (
    <>
      <Flex.Box x align="center" className={CSS.B(B)}>
        <Input.Text
          ref={inputRef}
          size="small"
          level="h5"
          color={9}
          variant="text"
          grow
          startContent={SEARCH_ICON}
          endContent={
            term !== "" && (
              <Button.Button
                variant="text"
                size="small"
                square
                textColor={9}
                tooltip="Clear search"
                onClick={clear}
              >
                <Icon.Close />
              </Button.Button>
            )
          }
          value={term}
          onChange={onTermChange}
          onKeyDown={handleKeyDown}
          onPaste={handlePaste}
          placeholder="Search channels..."
        />
        {children}
      </Flex.Box>
      {missing.length > 0 && (
        <Text.Text level="small" status="warning" className={CSS.BE(B, "missing")}>
          Not found: {missing.join(", ")}
        </Text.Text>
      )}
    </>
  );
};
