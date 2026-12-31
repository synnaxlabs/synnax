// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/telem/control/parts/Icon.css";

import type { Button } from "@synnaxlabs/lyra/button";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { location } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/css";
import { describe, describeClick, isLocked } from "@/telem/control/parts/describe";
import { HolderButton } from "@/telem/control/parts/HolderButton";
import {
  useActions,
  useRead,
  useSnapshot,
  useStore,
} from "@/telem/control/parts/Provider";
import type { Snapshot, Store } from "@/telem/control/parts/store";
import { usePointing } from "@/telem/control/parts/usePointing";

export const ICON_CLASS = CSS.B("control-icon");

const point = (store: Store, parts: string[] | null): void =>
  store.setPointed(parts?.[0] ?? null);

interface SharedProps extends Omit<
  Button.ButtonProps,
  "children" | "onClick" | "part" | "color"
> {
  /** part is the key of the part that the icon is for. */
  part: string;
  /** inert is true while a click takes no control, such as in edit mode. */
  inert?: boolean;
}

export interface IconProps extends SharedProps {
  /** persistent shows the icon also while nobody has control. */
  persistent?: boolean;
  /**
   * concealed shows the icon only for a moment after a command that could not go out,
   * because another has control of the part.
   */
  concealed?: boolean;
  /** room keeps the place of the icon while nobody has control. */
  room?: boolean;
}

interface ShownProps extends SharedProps, Pick<Snapshot, "holder" | "lost"> {
  noticed: boolean;
  /** changes is the count that restarts the glow, and zero for no glow. */
  changes: number;
  onSettled: () => void;
}

const Shown = ({
  part,
  inert = false,
  holder,
  lost,
  noticed,
  changes,
  onSettled,
  className,
  hideTooltip = false,
  ...rest
}: ShownProps): ReactElement => {
  const store = useStore();
  const { disabled, isDenied, takeParts, returnParts } = useActions();
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const pointer = usePointing([part], point);
  const idle = disabled || inert || isDenied([part]);
  const locked = isLocked(holder);
  const state = describe(holder, lost);
  const text = idle ? state : `${state} ${describeClick(holder)}`;
  const answer = idle || locked ? text : `${state} Click this icon to take control.`;
  return (
    <>
      <HolderButton
        ref={setAnchor}
        holder={holder}
        className={CSS.cls(
          ICON_CLASS,
          lost && CSS.BM("control-icon", "lost"),
          noticed && CSS.BM("control-icon", "noticed"),
          (idle || locked) && CSS.BM("control-icon", "inert"),
          className,
        )}
        aria-label={text}
        tooltip={hideTooltip ? undefined : text}
        tooltipLocation={location.BOTTOM_CENTER}
        hideTooltip={noticed}
        onClick={(e) => {
          // The second click of a double click would undo the first.
          if (idle || e.detail > 1) return;
          if (holder?.mine === true) returnParts([part]);
          else if (locked) store?.refuse(part);
          else takeParts([part]);
        }}
        {...pointer}
        {...rest}
      >
        {changes > 0 && (
          <span
            key={changes}
            className={CSS.BE("control-icon", "glow")}
            onAnimationEnd={onSettled}
          />
        )}
      </HolderButton>
      {noticed && anchor != null && (
        <Tooltip.Frame anchor={anchor} location={location.BOTTOM_CENTER}>
          <Text.Text level="small" color={11}>
            {answer}
          </Text.Text>
        </Tooltip.Frame>
      )}
    </>
  );
};

/**
 * Icon shows who has control of a part, and a click on it takes or returns control of
 * only that part. It hides while nobody has control.
 */
export const Icon = ({
  persistent = false,
  concealed = false,
  room = false,
  ...rest
}: IconProps): ReactElement | null => {
  const { part } = rest;
  const { holder, lost, changes } = useSnapshot(part);
  const noticed = useRead((s) => s.getNotice() === part) ?? false;
  // The count of changes whose glow ended, so an icon that hides and shows again does
  // not glow for an old change.
  const [settled, setSettled] = useState(0);
  if (concealed && !noticed) return null;
  if (!concealed && !persistent && holder == null)
    return room ? (
      <div className={CSS.BE("control-icon", "room")} style={rest.style} />
    ) : null;
  return (
    <Shown
      {...rest}
      holder={holder}
      lost={lost}
      noticed={noticed}
      changes={changes > settled ? changes : 0}
      onSettled={() => setSettled(changes)}
    />
  );
};
