// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/collection/ExpandableItem.css";

import { Caret } from "@synnaxlabs/lyra/caret";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import {
  type HTMLAttributes,
  type KeyboardEvent,
  type ReactElement,
  type ReactNode,
  useState,
} from "react";

import { useItemClass } from "@/platform/collection/Table";
import { CSS } from "@/platform/css";
import { UsedBy } from "@/platform/used-by";

export interface ExpandableItemProps
  extends List.ItemProps<string>, Pick<UsedBy.PopoverProps, "uses"> {
  name: string;
  /** What the item is, for the last cell with its uses. Without it, no such cell. */
  kind?: UsedBy.PopoverProps["kind"];
  /** Renames the item, or false when the user cannot. */
  onRename: false | ((name: string) => void);
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Shows after the name, such as a badge. */
  badges?: ReactNode;
  /** The cells between the name and the uses. */
  children: ReactNode;
  /** Shows under the item while it is open. */
  details: ReactElement;
  /** Props of the region that holds the details, such as its name. */
  detailsProps: HTMLAttributes<HTMLDivElement>;
}

/**
 * An item of a {@link Table} that opens to show its details under it. Its first cell
 * holds the name, and its last cell the uses of an item that has a kind.
 */
export const ExpandableItem = ({
  name,
  onRename,
  kind,
  uses,
  open,
  onOpenChange,
  badges,
  children,
  details,
  detailsProps: { className: detailsClassName, ...detailsProps },
  ...props
}: ExpandableItemProps): ReactElement => {
  const { itemKey } = props;
  const itemClass = useItemClass(itemKey);
  const [element, setElement] = useState<HTMLElement | null>(null);
  const handleKeyDown = (ev: KeyboardEvent<HTMLElement>): void => {
    if (ev.target !== ev.currentTarget) return;
    if (ev.key === "ArrowRight") onOpenChange(true);
    else if (ev.key === "ArrowLeft") onOpenChange(false);
    else return;
    ev.preventDefault();
  };
  // No wrapper, so the checked items share the parent that the context menu searches.
  return (
    <>
      <Select.Item<string>
        {...props}
        ref={setElement}
        checkable
        align="center"
        aria-label={name}
        aria-expanded={open}
        tabIndex={0}
        onKeyDown={handleKeyDown}
        onActivate={() => onOpenChange(!open)}
        className={itemClass}
      >
        <List.Cells>
          <List.Cell>
            <Flex.Box x align="center" gap="small">
              <Caret.Animated enabled={open} enabledLoc="bottom" disabledLoc="right" />
              <Text.MaybeEditable
                id={List.itemNameID(itemKey)}
                value={name}
                onChange={onRename}
                allowDoubleClick={false}
                overflow="fade"
              />
              {badges}
            </Flex.Box>
          </List.Cell>
          {children}
          {kind != null && (
            <List.Cell>
              <UsedBy.Popover
                itemKey={itemKey}
                kind={kind}
                uses={uses}
                anchor={element}
              />
            </List.Cell>
          )}
        </List.Cells>
      </Select.Item>
      {open && (
        // A right click in the details keeps the browser's menu, not the table's.
        <div
          role="region"
          onContextMenu={(ev) => ev.stopPropagation()}
          {...detailsProps}
          className={CSS.cls(CSS.BE("expandable-item", "details"), detailsClassName)}
        >
          {details}
        </div>
      )}
    </>
  );
};
