// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/select/SingleTrigger.css";

import type { record } from "@synnaxlabs/x";
import {
  type DragEvent,
  type KeyboardEvent,
  type ReactElement,
  type ReactNode,
  useId,
} from "react";

import { Caret } from "@/caret";
import { CSS } from "@/css";
import { Dialog } from "@/dialog";
import { Haul } from "@/haul";
import type { Icon } from "@/icon";
import { Input } from "@/input";
import { List } from "@/list";
import type { Menu } from "@/menu";
import { CONTEXT_TARGET } from "@/menu/types";
import { useContext, useSelected } from "@/select/Context";
import { Label } from "@/select/Label";
import { staticCanDrop } from "@/select/MultipleTrigger";
import { NameEditor } from "@/select/NameEditor";
import { useIsFixed, useText } from "@/select/registry";
import { TriggerClear, useTriggerClear } from "@/select/TriggerClear";
import { useTriggerMenu } from "@/select/TriggerMenu";
import { preventEnterWhileOpen } from "@/select/use";

export interface SingleTriggerEntry<K extends record.Key> extends record.KeyedNamed<K> {
  icon?: Icon.ReactElement;
}

/** Props for {@link SingleTrigger}. */
export interface SingleTriggerProps extends Omit<
  Dialog.TriggerProps,
  "variant" | "onDrop"
> {
  /**
   * The trigger's chassis. A shadow trigger reads as its value: no box at rest, a
   * border on hover, and a box while open. Its caret shows on hover, on focus, and
   * while open.
   */
  variant?: Input.Variant;
  /** Haul item type this trigger accepts as a drop. Empty accepts nothing. */
  haulType?: string;
  /** Whether the trigger takes a dropped item of `haulType`. Defaults to every item. */
  canDropItem?: (item: Haul.Item) => boolean;
  placeholder?: string;
  icon?: Icon.ReactElement;
  /** Whether to render the icon alone, with no name and no caret. */
  iconOnly?: boolean;
  /**
   * Whether hovering the trigger shows a button that clears the selection, and Delete
   * or Backspace on the focused trigger clears it. The button covers the icon, or the
   * caret when there is no icon. Single sets it from `allowNone`.
   */
  clearable?: boolean;
  /** Chooses an icon from the selected entry, overriding `icon`. */
  renderIcon?: (entry: unknown) => Icon.ReactElement | undefined;
  /** Returns the text that names the selected entry. Defaults to its `name`. */
  getName?: (entry: unknown) => string | undefined;
  /** Renders the drag preview of the selected entry. Defaults to its icon and name. */
  renderHaulPreview?: (entry: unknown) => ReactNode;
  /**
   * Decides which drags the trigger takes. Defaults to a drag with an entry of
   * `haulType` that is not selected.
   */
  canDrop?: Haul.CanDrop;
  /**
   * Takes a drop and returns the items it used. Defaults to selecting the first dropped
   * entry that is not selected.
   */
  onDrop?: Haul.OnDrop;
  /**
   * Renders content from the selected entry at the trailing edge, before the caret. An
   * icon-only trigger shows none.
   */
  renderEndContent?: (entry: unknown) => ReactNode;
  /**
   * Whether the trigger drops its name and caret when too narrow to read the name. A
   * tooltip then shows the name. The caller must size the select, because the
   * trigger's width no longer depends on the name.
   */
  collapsible?: boolean;
  /**
   * The context menu of a chosen item. A right click on the item in the trigger opens
   * it with the key of that item. A fixed item and an icon-only trigger have none.
   */
  menu?: Menu.ContextMenuProps["menu"];
}

const LABEL_SELECTOR = `:scope > .${CSS.BE("select", "label")}`;

const nameReadable = (anchor: HTMLElement): boolean => {
  const label = anchor.querySelector<HTMLElement>(LABEL_SELECTOR);
  if (label == null) return false;
  return (
    getComputedStyle(label).display !== "none" && label.scrollWidth <= label.clientWidth
  );
};

/** The button of a {@link Single} selection, showing the selected entry's name. */
export const SingleTrigger = <K extends record.Key>({
  haulType = "",
  canDropItem,
  placeholder,
  icon: baseIcon,
  disabled,
  iconOnly = false,
  hideCaret = false,
  variant: triggerVariant = "outlined",
  renderIcon,
  getName,
  renderHaulPreview,
  canDrop: canDropProp,
  onDrop,
  renderEndContent,
  collapsible = false,
  clearable = false,
  preview,
  className,
  status,
  tooltip,
  hideTooltip,
  id: idProp,
  onKeyDown,
  menu,
  ...rest
}: SingleTriggerProps): ReactElement => {
  const allSelected = useSelected<K>();
  const triggerMenu = useTriggerMenu(menu, disabled);
  const { setSelected } = useContext<K>();
  const [selected] = allSelected;
  const fixed = useIsFixed(selected);
  const fixedText = useText(selected);
  const item = List.useItem<K, SingleTriggerEntry<K>>(selected);
  const { icon } = item ?? {};
  const name = getName?.(item) ?? item?.name;
  const resolvedIcon = renderIcon?.(item) ?? icon ?? baseIcon;
  const endContent = iconOnly ? undefined : renderEndContent?.(item);
  const canDrop: Haul.CanDrop = (hauled) => {
    if (disabled === true || preview === true) return false;
    return canDropProp == null
      ? staticCanDrop(hauled, haulType, allSelected, canDropItem)
      : canDropProp(hauled);
  };
  const selectDropped: Haul.OnDrop = ({ items }) => {
    const dropped = Haul.filterByType(haulType, items).filter(
      (h) => canDropItem?.(h) !== false,
    );
    const next = dropped.find((h) => !allSelected.includes(h.key as K));
    if (next != null) setSelected([next.key as K]);
    return dropped;
  };
  const { startDrag, onDragEnd, ...dropProps } = Haul.useDragAndDrop({
    type: haulType,
    canDrop,
    onDrop: onDrop ?? selectDropped,
  });
  // A drag copies the selection: a single select must keep its value. Only a key that
  // resolves to an entry drags, so an empty sentinel such as 0 never does.
  const draggable =
    haulType !== "" && item != null && !fixed && disabled !== true && preview !== true;
  const handleDragStart = (event: DragEvent<HTMLElement>) => {
    if (item == null) return;
    startDrag({
      event,
      items: [{ key: item.key, type: haulType }],
      preview: renderHaulPreview?.(item) ?? (
        <Haul.Preview icon={resolvedIcon} name={name ?? item.key} />
      ),
    });
  };
  const baseId = useId();
  const id = idProp ?? baseId;
  const labelId = `${baseId}-label`;
  // A self-reference reads the trigger's own aria-label, so the name becomes the
  // aria-label followed by the selection.
  const shown = fixed ? fixedText : (name ?? (preview === true ? "None" : placeholder));
  const { visible, variant } = Dialog.useContext();
  const clear = useTriggerClear<K>({ clearable, disabled, preview });
  const clearOnIcon = clear.canClear && resolvedIcon != null;
  const clearOnCaret =
    clear.canClear && !clearOnIcon && variant !== "modal" && !hideCaret && !iconOnly;
  const clearShown = clearOnIcon || clearOnCaret;
  const handleKeyDown = (e: KeyboardEvent<HTMLElement>): void => {
    onKeyDown?.(e);
    preventEnterWhileOpen(e, visible);
    clear.handleKeyDown(e);
  };
  const itemStatus = Input.useItemStatus(
    {
      status,
      tooltip: tooltip ?? (collapsible ? shown : undefined),
      hideTooltip: hideTooltip ?? (collapsible ? nameReadable : undefined),
      "aria-invalid": rest["aria-invalid"],
      "aria-describedby": rest["aria-describedby"],
    },
    triggerVariant === "outlined" && preview !== true,
  );
  const labelledBySelection =
    rest["aria-label"] != null &&
    !iconOnly &&
    selected != null &&
    (name != null || fixed);
  const edit = triggerMenu.getEdit(selected);
  let content: ReactNode = shown;
  if (edit != null && name != null)
    content = <NameEditor edit={edit}>{name}</NameEditor>;
  const hasMenu = menu != null && item != null && !fixed && !iconOnly;
  const trigger = (
    <Dialog.Trigger
      id={id}
      field
      variant={triggerVariant}
      gap="small"
      className={CSS.cls(
        name == null && !fixed ? CSS.BM("select-single-trigger", "empty") : null,
        collapsible && CSS.BM("select-single-trigger", "collapsible"),
        clearShown && clear.className,
        hasMenu && CONTEXT_TARGET,
        className,
      )}
      data-menu-key={hasMenu ? selected : undefined}
      onContextMenu={triggerMenu.onContextMenu}
      disabled={disabled}
      draggable={draggable && edit == null}
      onDragStart={draggable ? handleDragStart : undefined}
      onDragEnd={onDragEnd}
      {...dropProps}
      {...rest}
      onKeyDown={handleKeyDown}
      aria-labelledby={
        labelledBySelection ? `${id} ${labelId}` : rest["aria-labelledby"]
      }
      status={itemStatus.status}
      aria-invalid={itemStatus["aria-invalid"]}
      aria-describedby={itemStatus["aria-describedby"]}
      tooltip={itemStatus.tooltip}
      hideTooltip={itemStatus.hideTooltip}
      preview={preview}
      hideCaret={hideCaret || iconOnly || clearOnCaret}
    >
      {clearOnIcon ? (
        <TriggerClear name={name ?? fixedText}>{resolvedIcon}</TriggerClear>
      ) : (
        resolvedIcon
      )}
      {!iconOnly && (
        <Label itemKey={selected} id={labelId}>
          {content}
        </Label>
      )}
      {endContent != null && (
        <span className={CSS.BE("select-single-trigger", "end")}>{endContent}</span>
      )}
      {clearOnCaret && (
        <TriggerClear name={name ?? fixedText}>
          <Caret.Animated enabled={visible} enabledLoc="bottom" disabledLoc="left" />
        </TriggerClear>
      )}
    </Dialog.Trigger>
  );
  return (
    <>
      {trigger}
      {triggerMenu.menu}
    </>
  );
};
