// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/PathInput.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import {
  type KeyboardEvent,
  type MouseEvent,
  type ReactElement,
  useRef,
  useState,
} from "react";

import { isHandlePath, SEPARATOR, splitPath } from "@/platform/channel/folders";
import { CSS } from "@/platform/css";

// Picks no folder. No folder has this path.
const TOP = SEPARATOR;

const startsWith = (path: string, typed: string): boolean =>
  path.toLowerCase().startsWith(typed.toLowerCase());

/**
 * @returns whether the path that the Core gives can answer for the typed folder. The
 * Core makes handles of other text, so only the depth of such a folder tells.
 */
const isInFolder = (path: string, folder: string): boolean =>
  isHandlePath(folder.slice(0, -1))
    ? startsWith(path, folder)
    : path.split(SEPARATOR).length === folder.split(SEPARATOR).length;

/**
 * @returns the folders that the typed text starts, then those where it starts a name on
 * the path.
 */
const matching = (folders: string[], typed: string): string[] => {
  const starts: string[] = [];
  const holds: string[] = [];
  folders.forEach((folder) => {
    if (startsWith(folder, typed)) starts.push(folder);
    else if (folder.split(SEPARATOR).some((name) => startsWith(name, typed)))
      holds.push(folder);
  });
  return [...starts, ...holds];
};

interface Listing {
  isOpen: boolean;
  /** The user typed since the list opened, so the text picks what it shows. */
  isTyped: boolean;
}

const CLOSED: Listing = { isOpen: false, isTyped: false };
const TYPED: Listing = { isOpen: true, isTyped: true };
const ALL: Listing = { isOpen: true, isTyped: false };

const FolderItem = (props: Select.ItemProps<string>): ReactElement => {
  const { folder: parents, name } = splitPath(props.itemKey);
  return (
    <Select.Item {...props} textValue={props.itemKey}>
      <Icon.Group />
      <Text.Text el="span" overflow="fade">
        {name}
      </Text.Text>
      {parents !== "" && (
        <Text.Text level="small" color={9} overflow="fade">
          {parents.slice(0, -1)}
        </Text.Text>
      )}
    </Select.Item>
  );
};

// Keeps the focus in the field, so the user goes on typing after a pick.
const keepFocus = (e: MouseEvent<HTMLElement>): void => e.preventDefault();

interface FieldProps
  extends
    Input.Control<string>,
    Pick<PathInputProps, "planned" | "aria-label" | "onFocus"> {
  listing: Listing;
  visible: boolean;
  onListingChange: (listing: Listing) => void;
  onPick: (folder: string) => void;
}

const Field = ({
  value,
  onChange,
  planned,
  listing,
  visible,
  onListingChange,
  onPick,
  ...rest
}: FieldProps): ReactElement => {
  const inputRef = useRef<HTMLInputElement>(null);
  const hovered = Select.useHovered<string>();
  const { folder, name } = splitPath(value);
  // The Core names a channel with no name, and answers for the text of a moment ago.
  const isPlanned =
    value !== "" && name === "" && planned != null && isInFolder(planned, folder);
  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement>): void => {
    if (!visible) {
      if (e.key !== "ArrowDown") return;
      e.preventDefault();
      // The list would take the key that opens it as its first move.
      e.stopPropagation();
      onListingChange(ALL);
      return;
    }
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      onListingChange(CLOSED);
    } else if (e.key === "Tab" && !e.shiftKey && hovered != null) {
      e.preventDefault();
      onPick(hovered);
    }
  };
  const handleChange = (next: string): void => {
    onChange(next);
    onListingChange(TYPED);
  };
  const handleToggle = (): void => {
    inputRef.current?.focus();
    onListingChange(visible ? CLOSED : ALL);
  };
  return (
    <>
      <Input.Text
        {...rest}
        ref={inputRef}
        value={value}
        onChange={handleChange}
        onKeyDown={handleKeyDown}
        onBlur={() => onListingChange(CLOSED)}
        placeholder={planned ?? "Channel name"}
        spellCheck={false}
        full="x"
        endContent={
          <Button.Button
            variant="text"
            size="small"
            tooltip="Choose folder"
            aria-label="Choose folder"
            aria-expanded={visible && !listing.isTyped}
            // The arrow keys open the list too.
            tabIndex={-1}
            onMouseDown={keepFocus}
            onClick={handleToggle}
          >
            <Icon.Group />
          </Button.Button>
        }
      />
      <div className={CSS.BE("channel-path", "text")} aria-hidden>
        <Text.Text gap={0} overflow="fade">
          <span className={CSS.BE("channel-path", "typed")}>
            <span className={CSS.BE("channel-path", "folder")}>{folder}</span>
            {name}
          </span>
          {isPlanned && (
            <span className={CSS.BE("channel-path", "planned")}>
              {splitPath(planned).name}
            </span>
          )}
        </Text.Text>
      </div>
    </>
  );
};

export interface PathInputProps
  extends
    Input.Control<string>,
    Pick<
      Input.TextProps,
      "aria-label" | "autoFocus" | "disabled" | "preview" | "onFocus"
    > {
  /** The paths of the folders that exist, in order. */
  folders?: string[];
  /** The path that the Core gives the channel. Shows where the user typed no name. */
  planned?: string;
}

const NO_FOLDERS: string[] = [];

/**
 * An input for the path of a new channel: its folders, then its name. The folders are
 * dim until the user edits the path, and complete as the user types.
 */
export const PathInput = ({
  value,
  onChange,
  folders = NO_FOLDERS,
  planned,
  disabled = false,
  preview = false,
  ...rest
}: PathInputProps): ReactElement => {
  const [listing, setListing] = useState(CLOSED);
  const { folder, name } = splitPath(value);
  if (disabled || preview)
    return (
      <Input.Text
        {...rest}
        value={value}
        onChange={onChange}
        placeholder={planned}
        disabled={disabled}
        preview={preview}
        full="x"
      />
    );
  const { isOpen, isTyped } = listing;
  const data = isTyped ? matching(folders, value) : folders;
  const isVisible = isOpen && (!isTyped || (value !== "" && data.length > 0));
  const handlePick = (next: string | null): void => {
    if (next == null) return;
    const kept = isTyped ? "" : name;
    onChange(next === TOP ? kept : `${next}${SEPARATOR}${kept}`);
    setListing(CLOSED);
  };
  const isCompleted = isTyped && data.length > 0 && startsWith(data[0], value);
  return (
    <Dialog.Frame
      variant="connected"
      visible={isVisible}
      onVisibleChange={() => setListing(CLOSED)}
      className={CSS.B("channel-path")}
    >
      <Select.Frame<string, undefined>
        data={data}
        value={isTyped || folder === "" ? undefined : folder.slice(0, -1)}
        onChange={handlePick}
        initialHover={isCompleted ? 0 : -1}
        searchText={value}
        closeDialogOnSelect
      >
        <Field
          {...rest}
          value={value}
          onChange={onChange}
          planned={planned}
          listing={listing}
          visible={isVisible}
          onListingChange={setListing}
          onPick={handlePick}
        />
        <Select.Dialog aria-label="Folders" onMouseDown={keepFocus}>
          <Select.Body<string>
            resourceName="folder"
            emptyContent="No folders yet"
            footer={
              !isTyped &&
              folder !== "" && (
                <Select.Item itemKey={TOP} textValue="No folder">
                  <Icon.None />
                  No folder
                </Select.Item>
              )
            }
          >
            {({ key, ...item }) => <FolderItem key={key} {...item} />}
          </Select.Body>
        </Select.Dialog>
      </Select.Frame>
    </Dialog.Frame>
  );
};
