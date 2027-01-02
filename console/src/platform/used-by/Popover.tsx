// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/used-by/Popover.css";

import { resource } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Text } from "@synnaxlabs/lyra/text";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { location } from "@synnaxlabs/x";
import { type ReactElement, useId } from "react";

import { CSS } from "@/platform/css";
import { List, type Selects } from "@/platform/used-by/List";
import type { Use } from "@/platform/used-by/uses";

const POPOVER_LOCATION = {
  targetCorner: location.BOTTOM_RIGHT,
  dialogCorner: location.TOP_RIGHT,
};

/** Returns the ID of the popover that lists the uses of the item with the key. */
export const dialogID = (key: string): string => `used-by-${key}`;

const defaultLabel = (count: number): string => `Used by ${count}`;

export interface PopoverProps {
  /** The key of the item, which names its popover for {@link dialogID}. */
  itemKey: string;
  /** The kind of the item, such as "secret". */
  kind: string;
  /** The uses of the item, or undefined while they load. */
  uses?: Use[];
  /** The element the popover opens below. */
  anchor: HTMLElement | null;
  /**
   * Selects a use of a resource type in place of its tree item, and closes the popover.
   * Keyed by the type.
   */
  selects?: Selects;
  /** The text of the count. Defaults to "Used by" and the count. */
  label?: (count: number) => string;
  /** Shows before the text of the count, such as the icon of the item's type. */
  icon?: ReactElement;
}

// The frame gives the focus back to its trigger when Escape closes the popover.
const Count = (props: Button.ButtonProps): ReactElement => {
  const { triggerRef } = Dialog.useContext();
  return (
    <Button.Button
      ref={triggerRef}
      variant="text"
      size="small"
      textColor={9}
      onDoubleClick={stopPropagation}
      {...props}
    />
  );
};

/**
 * The count of the resources that use an item. Hovering or clicking it opens a popover
 * that lists them, as does {@link dialogID} through `Dialog.open`.
 */
export const Popover = ({
  itemKey,
  kind,
  uses,
  anchor,
  selects,
  label = defaultLabel,
  icon,
}: PopoverProps): ReactElement => {
  const { close, frame, trigger, dialog } = Dialog.useHoverOpen();
  const titleID = useId();
  // A resource that both reads and writes the item counts once.
  const count = new Set(uses?.map(({ id }) => resource.idToString(id))).size;
  return (
    <Dialog.Frame
      id={dialogID(itemKey)}
      anchor={anchor}
      {...frame}
      location={POPOVER_LOCATION}
    >
      {count > 0 && (
        <Count {...trigger}>
          {icon}
          {label(count)}
        </Count>
      )}
      <Dialog.Dialog
        aria-labelledby={titleID}
        background={1}
        rounded="medium"
        className={CSS.BE("used-by", "popover")}
        {...dialog}
        onClick={stopPropagation}
      >
        <Text.Text
          id={titleID}
          level="small"
          color={9}
          className={CSS.BE("used-by", "label")}
        >
          Used by
        </Text.Text>
        {uses != null && (
          <List kind={kind} uses={uses} selects={selects} onSelect={close} />
        )}
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
