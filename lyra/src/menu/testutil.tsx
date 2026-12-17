// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { Menu } from "@/menu";
import { Select } from "@/select";

/**
 * Opens the context menu of the element as the menu keys open it: on the focused
 * element, with no press. A right click in WebKit moves the focus to the body, and the
 * pointer move makes WebKit draw no frame for seconds, so a later Playwright click or
 * hover waits on a frame that is late.
 * @throws {Error} if the element is not an HTML element.
 */
export const openFromKeyboard = (element: Element): HTMLElement => {
  if (!(element instanceof HTMLElement)) throw new Error("not an HTML element");
  element.focus();
  element.dispatchEvent(
    new MouseEvent("contextmenu", { bubbles: true, cancelable: true }),
  );
  return element;
};

export interface LabelsProps {
  /** The keys of the options, which the options show as their text. */
  data: string[];
  value?: string[];
  onChange?: (keys: string[], extra: { clicked: string | null }) => void;
  onSearch?: (term: string) => void;
  /** Whether the menu search lists the options of the submenu. */
  filtered?: boolean;
  footer?: ReactElement;
  /** Shows before the text of each option. */
  icon?: ReactElement;
}

/** Labels is a submenu that selects many labels from a searchable list. */
export const Labels = ({
  data,
  value = [],
  onChange = () => {},
  onSearch = () => {},
  filtered,
  footer,
  icon,
}: LabelsProps): ReactElement => (
  <Menu.Sub itemKey="labels" textValue="Labels">
    <Menu.SubTrigger>Labels</Menu.SubTrigger>
    <Select.Frame<string, undefined>
      multiple
      data={data}
      value={value}
      onChange={onChange}
    >
      <Select.Dialog surface="menu" filtered={filtered} aria-label="Labels">
        <Select.Body<string> resourceName="label" onSearch={onSearch} footer={footer}>
          {({ key, ...p }) => (
            <Select.Item<string> key={key} {...p}>
              {icon}
              {key}
            </Select.Item>
          )}
        </Select.Body>
      </Select.Dialog>
    </Select.Frame>
  </Menu.Sub>
);

export interface ChooseProps {
  /** Called with the element that holds focus when an item is clicked. */
  onChoose: (focused: Element | null) => void;
}

/** MoveSub is a submenu whose one item reports the element that holds focus. */
export const MoveSub = ({ onChoose }: ChooseProps): ReactElement => (
  <Menu.Sub itemKey="move" textValue="Move">
    <Menu.SubTrigger>Move</Menu.SubTrigger>
    <Menu.Dialog aria-label="Move">
      <Menu.Menu>
        <Menu.Item itemKey="up" onClick={() => onChoose(document.activeElement)}>
          Up
        </Menu.Item>
      </Menu.Menu>
    </Menu.Dialog>
  </Menu.Sub>
);

export interface ChooseMenuProps extends ChooseProps {
  /** Whether the menu holds a {@link MoveSub} below its item. */
  sub?: boolean;
}

/** ChooseMenu is a context menu, opened from a button, whose items report focus. */
export const ChooseMenu = ({
  onChoose,
  sub = false,
}: ChooseMenuProps): ReactElement => {
  const ctx = Menu.useContextMenu();
  return (
    <Menu.ContextMenu
      menu={() => (
        <Menu.Menu>
          <Menu.Item itemKey="edit" onClick={() => onChoose(document.activeElement)}>
            Edit
          </Menu.Item>
          {sub && <MoveSub onChoose={onChoose} />}
        </Menu.Menu>
      )}
      {...ctx}
    >
      <button onContextMenu={ctx.open}>Opener</button>
    </Menu.ContextMenu>
  );
};
