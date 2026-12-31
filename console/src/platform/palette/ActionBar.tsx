// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { type ReactElement, useLayoutEffect, useRef, useState } from "react";

import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { useStale } from "@/platform/palette/stale";

/** The key that runs an action on the highlighted result. */
export type Slot = "enter" | "beside" | "alt" | "rename";

/** An action on the highlighted result, run by its key or its button. */
export interface Action {
  slot: Slot;
  label: string;
  onClick: () => void;
}

/** Runs the second action of the highlighted result. The action bar provides it. */
export const SECOND_ACTION_COMMAND = "palette_run_second_action";

/** Runs the third action of the highlighted result. The action bar provides it. */
export const THIRD_ACTION_COMMAND = "palette_run_third_action";

/** Opens the menu of the highlighted result. The action bar provides it. */
export const MORE_ACTIONS_COMMAND = "palette_show_more_actions";

// Enter is the click of the highlighted result, which the list cursor runs.
const SHORTCUTS: Record<Slot, string | Shortcut.Binding> = {
  enter: Shortcut.parse("Enter"),
  beside: SECOND_ACTION_COMMAND,
  alt: THIRD_ACTION_COMMAND,
  rename: ContextMenu.RENAME_COMMAND,
};

/** @returns a ref for the bar, and how many actions fit on it from the left. */
const useFit = (labels: string): [(el: HTMLDivElement | null) => void, number] => {
  const [count, setCount] = useState(Number.POSITIVE_INFINITY);
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  useLayoutEffect(() => {
    if (el == null) return;
    const measure = () => {
      const [actions, more] = Array.from(el.children) as HTMLElement[];
      const style = getComputedStyle(el);
      let room =
        el.clientWidth -
        parseFloat(style.paddingLeft) -
        parseFloat(style.paddingRight) -
        more.offsetWidth -
        parseFloat(style.columnGap);
      let n = 0;
      for (const button of Array.from(actions.children) as HTMLElement[]) {
        room -= button.offsetWidth;
        // The first action never folds.
        if (room < 0 && n > 0) break;
        n++;
      }
      setCount(n);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [el, labels]);
  return [setEl, count];
};

export interface ActionBarProps {
  /** The actions of the highlighted result, Enter first. */
  actions: Action[];
}

/**
 * The actions of the highlighted result, each with its key. It provides the commands of
 * the actions and of More while it is mounted, so their keys never reach the workspace,
 * even when the result has no action for a key. The keys do nothing until the results
 * answer the text in the search field. Actions that do not fit fold into More, which
 * opens the menu of the result. Render it at the foot of a palette pane, inside the
 * palette's list.
 */
export const ActionBar = ({ actions }: ActionBarProps): ReactElement => {
  const { close } = Dialog.useContext();
  const hovered = Select.useHovered<string>();
  const getElement = List.useGetElement();
  const moreRef = useRef<HTMLButtonElement>(null);
  const [setBar, fits] = useFit(actions.map(({ label }) => label).join("|"));
  const run = ({ onClick }: Action) => {
    onClick();
    close();
  };
  const openMenu = () => {
    const element = hovered == null ? null : getElement(hovered);
    if (element == null) return;
    const more = moreRef.current?.getBoundingClientRect();
    Menu.openContextMenu(
      element,
      more == null ? undefined : { x: more.left, y: more.top },
    );
  };
  const stale = useStale();
  const runSlot = (slot: Slot): void => {
    if (stale) return;
    const action = actions.find((a) => a.slot === slot);
    if (action != null) run(action);
  };
  Shortcut.useCommand(SECOND_ACTION_COMMAND, () => runSlot("beside"));
  Shortcut.useCommand(THIRD_ACTION_COMMAND, () => runSlot("alt"));
  Shortcut.useCommand(ContextMenu.RENAME_COMMAND, () => runSlot("rename"));
  Shortcut.useCommand(MORE_ACTIONS_COMMAND, () => {
    if (!stale) openMenu();
  });
  return (
    <Flex.Box
      x
      justify="between"
      align="center"
      gap="small"
      className={CSS.BE("palette", "action-bar")}
      ref={setBar}
    >
      <Flex.Box x gap={0}>
        {actions.map((action, i) => (
          <Button.Button
            key={action.slot}
            variant="text"
            // Enter is the action a person takes without reading the list.
            textColor={action.slot === "enter" ? 11 : 9}
            shortcut={SHORTCUTS[action.slot]}
            onClick={() => run(action)}
            className={CSS.cls(i >= fits && CSS.BEM("palette", "action", "folded"))}
          >
            {action.label}
          </Button.Button>
        ))}
      </Flex.Box>
      <Button.Button
        ref={moreRef}
        variant="text"
        textColor={9}
        shortcut={MORE_ACTIONS_COMMAND}
        onClick={openMenu}
      >
        More
      </Button.Button>
    </Flex.Box>
  );
};

export interface ActionItemsProps {
  actions: Action[];
}

/**
 * The actions as menu items with their keys, to lead the menu of the result. They are a
 * group of their own, since they show no icons.
 */
export const ActionItems = ({ actions }: ActionItemsProps): ReactElement => (
  <>
    {actions.map(({ slot, label, onClick }) => (
      <Menu.Item
        key={slot}
        itemKey={`palette-${slot}`}
        onClick={onClick}
        shortcut={SHORTCUTS[slot]}
      >
        {label}
      </Menu.Item>
    ))}
    <Menu.Divider />
  </>
);
