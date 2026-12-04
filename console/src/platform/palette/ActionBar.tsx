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
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { type ReactElement, useLayoutEffect, useRef, useState } from "react";

import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";

/** The key that runs an action on the highlighted result. */
export type Slot = "enter" | "beside" | "alt" | "rename";

/** An action on the highlighted result, run by its key or its button. */
export interface Action {
  slot: Slot;
  label: string;
  onClick: () => void;
}

const TRIGGERS: Record<Slot, Triggers.Trigger> = {
  enter: ["Enter"],
  beside: ["Control", "Enter"],
  alt: ["Alt", "Enter"],
  rename: ContextMenu.RENAME_TRIGGER,
};

/** Opens the full menu of the highlighted result. */
const MORE_TRIGGER: Triggers.Trigger = ["Control", "K"];

type Mode = Exclude<Slot, "enter" | "rename"> | "more" | "none";

// Enter is not here: it is the click of the highlighted row. Rename is a command.
const CONFIG: Triggers.ModeConfig<Mode> = {
  defaultMode: "none",
  modes: {
    none: [],
    beside: [TRIGGERS.beside],
    alt: [TRIGGERS.alt],
    more: [MORE_TRIGGER],
  },
};

const FLATTENED = Triggers.flattenConfig(CONFIG);

// Above the select cursor, which takes a modified Enter as Enter at the default
// priority.
const PRIORITY = 1;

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
 * The actions of the highlighted result, each with its key. It binds the keys of the
 * actions and of More while it is mounted, and stops them from reaching the select
 * cursor or the workspace, even when the result has no action for a key. Actions that
 * do not fit fold into More, which opens the menu of the result. Render it at the foot
 * of a palette pane, inside the palette's list.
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
  Triggers.use({
    triggers: FLATTENED,
    priority: PRIORITY,
    callback: ({ triggers, stage, stopPropagation }) => {
      stopPropagation();
      if (stage !== "start") return;
      const mode = Triggers.determineMode(CONFIG, triggers);
      if (mode === "more") return openMenu();
      const action = actions.find(({ slot }) => slot === mode);
      if (action != null) run(action);
    },
  });
  Shortcut.useCommand(ContextMenu.RENAME_COMMAND, () => {
    const action = actions.find(({ slot }) => slot === "rename");
    if (action != null) run(action);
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
            triggerIndicator={TRIGGERS[action.slot]}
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
        triggerIndicator={MORE_TRIGGER}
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
 * The actions as menu items with their keys, to lead the menu of the result. They are
 * a group of their own, since they show no icons.
 */
export const ActionItems = ({ actions }: ActionItemsProps): ReactElement => (
  <>
    {actions.map(({ slot, label, onClick }) => (
      <Menu.Item
        key={slot}
        itemKey={`palette-${slot}`}
        onClick={onClick}
        triggerIndicator={TRIGGERS[slot]}
      >
        {label}
      </Menu.Item>
    ))}
    <Menu.Divider />
  </>
);
