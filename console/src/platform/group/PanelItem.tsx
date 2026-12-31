// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/group/PanelItem.css";

import { type panel, resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Color, Errors, Panel } from "@synnaxlabs/pluto";
import {
  type DragEvent,
  type FC,
  type ReactElement,
  type ReactNode,
  useEffect,
  useState,
} from "react";
import { useDispatch } from "react-redux";

import { Appearance } from "@/platform/appearance";
import { CSS } from "@/platform/css";
import { Toolbar } from "@/platform/toolbar";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

const ITEM = "visualization-item";
const CARD = "visualization-card";

const NOTHING = (): null => null;

const PanelName = ({ panelKey }: { panelKey: panel.Key }): ReactElement => {
  Panel.useEnsure({ key: panelKey });
  const name = Panel.useName({ key: panelKey });
  const icon = Panel.useIcon({ key: panelKey });
  const resolve = Color.useResolve();
  const color = resolve(Panel.useColor({ key: panelKey }));
  return (
    <>
      {Appearance.renderIcon({ icon, color, fallback: Icon.Panel })}
      {name}
    </>
  );
};

/** Where the visualization is open: the first panel in the strip, and how many more. */
const Where = ({ holding }: { holding: panel.Key[] }): ReactElement => {
  const [first, ...rest] = Session.Panel.useSelectOrdered(holding);
  if (first == null) return <span className={CSS.BE(CARD, "closed")}>Not open</span>;
  return (
    <>
      <Errors.SuspenseBoundary loading={null} FallbackComponent={NOTHING}>
        <PanelName panelKey={first} />
      </Errors.SuspenseBoundary>
      {rest.length > 0 && ` +${rest.length}`}
    </>
  );
};

interface CardProps {
  name: string;
  icon: ReactNode;
  holding: panel.Key[];
  resourceKey: string;
  Fields: FC<{ resourceKey: string }>;
}

const Card = ({
  name,
  icon,
  holding,
  resourceKey,
  Fields,
}: CardProps): ReactElement => (
  <Toolbar.Card
    glyph={<span className={CSS.BE(CARD, "icon")}>{icon}</span>}
    name={name}
    fact={<Where holding={holding} />}
  >
    <Toolbar.CardSection className={CSS.BE(CARD, "facts")}>
      <Errors.SuspenseBoundary loading={null} FallbackComponent={NOTHING}>
        <Fields resourceKey={resourceKey} />
      </Errors.SuspenseBoundary>
    </Toolbar.CardSection>
  </Toolbar.Card>
);

const KEY_EVENTS = ["keydown", "keyup", "focusin", "focusout"] as const;

/**
 * Reports whether the keys of the tree rest on the item. A tree item never takes DOM
 * focus: the tree holds it, and its keys move the selection. So the keys rest on the
 * sole selected item while the tree shows keyboard focus, the test the rules of the
 * tree use, unless the pointer selected it.
 */
const useKeyed = (
  itemKey: string,
  item: HTMLElement | null,
): { keyed: boolean; onPointerDown: () => void } => {
  const { sole } = Select.useItemState(itemKey);
  const [visible, setVisible] = useState(false);
  const [pointed, setPointed] = useState(false);
  useEffect(() => {
    const tree = item?.closest<HTMLElement>('[role="tree"]');
    if (!sole || tree == null) return;
    const check = (e?: Event): void => {
      if (e?.type === "keydown") setPointed(false);
      setVisible(tree.matches(":focus-visible"));
    };
    check();
    KEY_EVENTS.forEach((type) => tree.addEventListener(type, check));
    return () => {
      KEY_EVENTS.forEach((type) => tree.removeEventListener(type, check));
      setVisible(false);
      setPointed(false);
    };
  }, [sole, item]);
  return { keyed: sole && visible && !pointed, onPointerDown: () => setPointed(true) };
};

/**
 * Marks the tabs and panels that hold the resource while on, and clears the mark when
 * it turns off or the item unmounts, as under a filter or a delete that fires no
 * pointer leave.
 */
const useMark = (id: resource.ID, on: boolean): void => {
  const dispatch = useDispatch();
  // A new object for the same resource must not mark it again.
  const key = resource.idToString(id);
  useEffect(() => {
    if (!on) return;
    dispatch(Session.Panel.mark({ id }));
    return () => {
      dispatch(Session.Panel.clearMarked({ id }));
    };
  }, [on, key, dispatch]);
};

/**
 * Creates the tree item of a visualization: one line with its icon, its name, and a
 * panel icon while a panel holds it. A hover or the keys of the tree open a card with
 * where it is open and its facts, and mark the tabs that hold it.
 */
export const createPanelItemContent = (
  Fields: FC<{ resourceKey: string }>,
): Tree.Content => {
  const Content = ({
    resource: res,
    icon,
    loading: _,
    itemKey,
    onDragStart,
    onDragEnd,
    ...rest
  }: Tree.ContentProps): ReactElement => {
    const highlight = Tree.useHighlight();
    const holding = Session.Panel.useKeysHolding(res.id);
    const [item, setItem] = useState<HTMLElement | null>(null);
    const { keyed, onPointerDown } = useKeyed(itemKey, item);
    const [hovered, setHovered] = useState(false);
    const [dragging, setDragging] = useState(false);
    useMark(res.id, (hovered || keyed) && !dragging && holding.length > 0);
    const handleDragStart = (e: DragEvent<HTMLDivElement>): void => {
      setDragging(true);
      setHovered(false);
      onDragStart?.(e);
    };
    const handleDragEnd = (e: DragEvent<HTMLDivElement>): void => {
      setDragging(false);
      onDragEnd?.(e);
    };
    return (
      <Tooltip.Dialog
        location={Toolbar.CARD_LOCATION}
        hide={dragging}
        open={keyed && !dragging}
      >
        <Card
          name={res.name}
          icon={icon}
          holding={holding}
          resourceKey={res.id.key}
          Fields={Fields}
        />
        <PTree.Item
          {...rest}
          ref={setItem}
          itemKey={itemKey}
          onPointerEnter={() => setHovered(true)}
          onPointerLeave={() => setHovered(false)}
          onPointerDown={onPointerDown}
          onDragStart={handleDragStart}
          onDragEnd={handleDragEnd}
        >
          {icon}
          <Text.MaybeEditable
            id={List.itemNameID(res.key)}
            value={res.name}
            onChange
            allowDoubleClick={false}
            className={CSS.BE("tree-item", "name")}
            overflow="fade"
            highlight={highlight}
          />
          <Tree.MatchGroup id={res.id} />
          {holding.length > 0 && (
            <span className={CSS.BE(ITEM, "open")} role="img" aria-label="Open">
              <Icon.Panel />
            </span>
          )}
        </PTree.Item>
      </Tooltip.Dialog>
    );
  };
  return Content;
};
