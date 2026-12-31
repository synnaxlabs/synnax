// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/disk/List.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Caret } from "@synnaxlabs/lyra/caret";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree } from "@synnaxlabs/lyra/tree";
import { math } from "@synnaxlabs/x";
import pluralize from "pluralize";
import {
  type CSSProperties,
  type PropsWithChildren,
  type ReactElement,
  useState,
} from "react";

import { DELETED, type Disk, type Item, type Top } from "@/feature/disk/data";
import { colored, indented, type LightProps } from "@/feature/disk/marks";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Framer } from "@/platform/framer";
import { Retention } from "@/platform/retention";
import { SavedData } from "@/platform/saved-data";

const B = "disk-list";

const MOST_LINES = 12;
const MORE_LINES = 50;

const find = (key: string, items: Item[]): Item | undefined => {
  for (const item of items) {
    const found = item.key === key ? item : find(key, item.children);
    if (found != null) return found;
  }
  return undefined;
};

export interface ListProps extends LightProps {
  disk: Disk;
  tree: Retention.Tree;
}

/** Lists what holds the saved data, the largest first, with when it is deleted. */
export const List = ({ disk, tree, lit, onLight }: ListProps): ReactElement => {
  const { tops, total, deleted } = disk;
  const most = Math.max(...tops.map(({ size }) => size));
  const menuProps = Menu.useContextMenu();
  const menu = ({ keys: [key] }: Menu.ContextMenuMenuProps): ReactElement | null => {
    const item = key == null ? undefined : find(key, tops);
    if (item?.id == null) return null;
    const { id, name, channels } = item;
    return (
      <ContextMenu.Menu>
        <Retention.RuleMenuItem id={id} name={name} />
        <Menu.Divider />
        <Framer.DeleteDataMenuItem
          {...(id.type === "group" ? { folders: [id.key] } : { channels })}
        />
      </ContextMenu.Menu>
    );
  };
  return (
    <>
      <Menu.ContextMenu menu={menu} {...menuProps} />
      <div
        role="treegrid"
        aria-label="Folders by size"
        className={Tree.RULED_CLASS}
        onContextMenu={menuProps.open}
      >
        <Line head>
          <Text.Text role="columnheader" level="small" color={9}>
            Name
          </Text.Text>
          <Text.Text
            role="columnheader"
            level="small"
            color={9}
            className={CSS.BE(B, "size")}
          >
            Size
          </Text.Text>
          <Text.Text role="columnheader" level="small" color={9}>
            Deletes after
          </Text.Text>
        </Line>
        <Line>
          <Text.Text role="gridcell" weight={500}>
            {Retention.ALL_CHANNELS.name}
          </Text.Text>
          <Text.Text role="gridcell" weight={500} className={CSS.BE(B, "size")}>
            {SavedData.nameSize(total)}
          </Text.Text>
          <RuleCell tree={tree} target={Retention.ALL_CHANNELS} />
        </Line>
        {tops.map((top) => (
          <Branch
            key={top.key}
            item={top}
            top={top}
            most={most}
            depth={0}
            tree={tree}
            lit={lit}
            onLight={onLight}
          />
        ))}
        {deleted > 0 && (
          <Deleted
            size={deleted}
            lit={lit === DELETED.key}
            onLight={(on) => onLight(on ? DELETED.key : undefined)}
          />
        )}
      </div>
    </>
  );
};

interface LineProps extends PropsWithChildren {
  /** The key of the item for its menu. Absent for a line that has none. */
  menuKey?: string;
  head?: boolean;
  lit?: boolean;
  level?: number;
  /** Absent for a line that holds no others. */
  expanded?: boolean;
  style?: CSSProperties;
  /** Called with whether the pointer is on the line. */
  onLight?: (on: boolean) => void;
}

const Line = ({
  menuKey,
  head = false,
  lit = false,
  level = 1,
  expanded,
  style,
  onLight,
  children,
}: LineProps): ReactElement => (
  <div
    role="row"
    aria-level={level}
    aria-expanded={expanded}
    data-menu-key={menuKey}
    className={CSS.cls(
      CSS.BE(B, "line"),
      head && CSS.BEM(B, "line", "head"),
      lit && CSS.BEM(B, "line", "lit"),
      menuKey != null && Menu.CONTEXT_TARGET,
    )}
    style={style}
    onPointerEnter={() => onLight?.(true)}
    onPointerLeave={() => onLight?.(false)}
  >
    {children}
    <Tree.Rules depth={level - 1} />
  </div>
);

interface BranchProps extends LightProps {
  item: Item;
  /** The item at the top that holds this one, or that is this one. */
  top: Top;
  /** The size that fills the bar. */
  most: number;
  depth: number;
  tree: Retention.Tree;
}

/** The line of an item, and the lines inside of it while it is open. */
const Branch = ({ item, depth, ...rest }: BranchProps): ReactElement => {
  const { top, most, tree, lit, onLight } = rest;
  const { key, id, name, size, channels, children } = item;
  const [open, setOpen] = useState(false);
  const [limit, setLimit] = useState(MOST_LINES);
  const opens = children.length > 0;
  const hidden = children.slice(limit);
  return (
    <>
      <Line
        menuKey={id == null ? undefined : key}
        level={depth + 1}
        expanded={opens ? open : undefined}
        lit={lit === top.key}
        style={{ ...colored(top.color, size / most), ...indented(depth) }}
        onLight={(on) => onLight(on ? top.key : undefined)}
      >
        <div role="gridcell">
          <Flex.Box
            x
            align="center"
            gap="small"
            el={opens ? "button" : "div"}
            className={CSS.cls(CSS.BE(B, "name"), opens && CSS.BEM(B, "name", "opens"))}
            onClick={opens ? () => setOpen(!open) : undefined}
          >
            <span className={CSS.BE(B, "caret")}>
              {opens && <Caret.Disclosure open={open} />}
            </span>
            {depth === 0 && <i className={CSS.BE(B, "swatch")} />}
            <Text.Text overflow="fade">{name}</Text.Text>
            {opens && id != null && (
              <Text.Text level="small" color={8} className={CSS.BE(B, "count")}>
                {pluralize("channel", channels.length, true)}
              </Text.Text>
            )}
          </Flex.Box>
        </div>
        <Flex.Box x align="center" role="gridcell" className={CSS.BE(B, "measure")}>
          <span className={CSS.BE(B, "share")} />
          <Text.Text className={CSS.BE(B, "size")}>
            {SavedData.nameSize(size)}
          </Text.Text>
        </Flex.Box>
        {id == null ? (
          <span role="gridcell" />
        ) : (
          <RuleCell tree={tree} target={{ id, name }} />
        )}
      </Line>
      {open &&
        children
          .slice(0, limit)
          .map((child) => (
            <Branch key={child.key} item={child} depth={depth + 1} {...rest} />
          ))}
      {open && hidden.length > 0 && (
        <Line level={depth + 2} style={indented(depth + 1)}>
          <div role="gridcell" className={CSS.BE(B, "more")}>
            <Button.Button
              variant="text"
              size="small"
              onClick={() => setLimit(limit + MORE_LINES)}
            >
              <Text.Text color={9}>{hidden.length.toLocaleString()} more</Text.Text>
            </Button.Button>
          </div>
          <Text.Text role="gridcell" color={9} className={CSS.BE(B, "size")}>
            {SavedData.nameSize(math.sum(hidden.map(({ size }) => size)))}
          </Text.Text>
        </Line>
      )}
    </>
  );
};

interface DeletedProps extends Pick<LineProps, "lit" | "onLight"> {
  size: number;
}

/** The line of the deleted samples, which are in no folder. */
const Deleted = ({ size, ...rest }: DeletedProps): ReactElement => (
  <Line style={colored(DELETED.color)} {...rest}>
    <Flex.Box
      x
      align="center"
      gap="small"
      role="gridcell"
      className={CSS.BE(B, "name")}
    >
      <span className={CSS.BE(B, "caret")} />
      <i className={CSS.BE(B, "swatch")} />
      <Text.Text color={9} overflow="fade">
        {DELETED.name}
      </Text.Text>
    </Flex.Box>
    <Text.Text role="gridcell" color={9} className={CSS.BE(B, "size")}>
      {SavedData.nameSize(size)}
    </Text.Text>
  </Line>
);

interface RuleCellProps {
  tree: Retention.Tree;
  target: Retention.Target;
}

/** Shows how long the data stays, and opens the rule that says so. */
const RuleCell = ({ tree, target }: RuleCellProps): ReactElement => {
  const open = Retention.useRuleModal();
  const applied = Retention.ruleOf(tree, target.id);
  const keep = applied?.rule.keep;
  const own = applied?.own ?? false;
  const { canSet, canRemove } = Retention.useRights(
    target,
    own ? applied?.rule : undefined,
  );
  return (
    <div role="gridcell">
      <Button.Button
        variant="text"
        size="small"
        className={CSS.BE(B, "rule")}
        tooltip={applied == null || own ? "Retention rule" : `Same as ${applied.name}`}
        onClick={() => open(target)}
      >
        <Text.Text color={own ? 11 : 8}>
          {keep == null ? "Never" : Retention.nameKeep(keep)}
        </Text.Text>
        {(canSet || canRemove) && <Icon.Edit color={8} />}
      </Button.Button>
    </div>
  );
};
