// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/control/Icon.css";

import type { Button } from "@synnaxlabs/lyra/button";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { location, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { type CSSProperties, type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/css";
import { describe, describeClick, isLocked } from "@/schematic/control/describe";
import { HolderButton } from "@/schematic/control/HolderButton";
import {
  useActions,
  useRead,
  useSnapshot,
  useStore,
} from "@/schematic/control/Provider";
import type { Snapshot } from "@/schematic/control/store";
import { Lens } from "@/schematic/lens";
import { Tooltip as SymbolTooltip } from "@/schematic/tooltip";
import { Diagram } from "@/vis/diagram";

export const ICON_CLASS = CSS.B("control-icon");

const SCALE = CSS.variable("control-icon-scale");

// How long a person points at an icon to read that another took the part.
const READ = TimeSpan.milliseconds(400);

export interface IconProps extends Omit<
  Button.ButtonProps,
  "children" | "onClick" | "part"
> {
  /** part is the key of the symbol that the icon is for. */
  part: string;
  /** side is the side of the body that the icon sits on. */
  side: location.Location;
  /** floating is true for an icon that nobody placed, which goes to a clear spot. */
  floating: boolean;
  /** movable is true while a person can drag the icon. */
  movable: boolean;
  /**
   * concealed shows the icon only in the Controls lens, and for a moment after a click
   * on the symbol that another has control of.
   */
  concealed: boolean;
}

interface ShownProps
  extends Omit<IconProps, "concealed">, Pick<Snapshot, "holder" | "lost"> {
  noticed: boolean;
  /** changes is the count that restarts the glow, and zero for no glow. */
  changes: number;
  onSettled: () => void;
}

const Shown = ({
  part,
  side,
  floating,
  movable,
  holder,
  lost,
  noticed,
  changes,
  onSettled,
  className,
  style,
  ...rest
}: ShownProps): ReactElement => {
  const store = useStore();
  const { disabled, takeParts, returnParts } = useActions();
  const { editable } = Diagram.useContext();
  const spot = useRead((s) => s.getSpot(part));
  const scale = useRead((s) => s.getScale()) ?? 1;
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [hovered, setHovered] = useState(false);
  // The effect also ends the hover of an icon that goes away under the pointer, which
  // gets no leave event.
  useEffect(() => {
    if (!hovered || store == null) return;
    const start = TimeStamp.now();
    store.setPointed(part);
    return () => {
      store.setPointed(null);
      if (TimeStamp.since(start).greaterThan(READ)) store.acknowledge([part]);
    };
  }, [hovered, store, part]);
  SymbolTooltip.useHidden(hovered || noticed);
  const idle = disabled || editable;
  const state = describe(holder, lost);
  const text = idle ? state : `${state} ${describeClick(holder)}`;
  const vars: CSSProperties = { ...style, [SCALE]: scale };
  if (floating && spot != null) {
    vars.left = spot.x;
    vars.top = spot.y;
  }
  return (
    <>
      <HolderButton
        ref={setAnchor}
        holder={holder}
        className={CSS.cls(
          ICON_CLASS,
          CSS.loc(side),
          floating && CSS.BM("control-icon", spot == null ? "below" : "floating"),
          lost && CSS.BM("control-icon", "lost"),
          noticed && CSS.BM("control-icon", "noticed"),
          (idle || isLocked(holder)) && CSS.BM("control-icon", "inert"),
          className,
        )}
        style={vars}
        aria-label={text}
        tooltip={movable ? undefined : text}
        tooltipLocation={location.BOTTOM_CENTER}
        hideTooltip={noticed}
        onClick={(e) => {
          // The second click of a double click would undo the first.
          if (idle || e.detail > 1) return;
          if (holder?.mine === true) returnParts([part]);
          else if (isLocked(holder)) store?.refuse(part);
          else takeParts([part]);
        }}
        onPointerEnter={() => setHovered(true)}
        onPointerLeave={() => setHovered(false)}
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
            {state}{" "}
            {isLocked(holder)
              ? describeClick(holder)
              : "Click this icon to take control."}
          </Text.Text>
        </Tooltip.Frame>
      )}
    </>
  );
};

/**
 * Icon shows who has control of a symbol, and a click on it takes or returns control of
 * only that symbol. It hides while nobody has control, except in the Controls lens.
 */
export const Icon = ({ concealed, ...rest }: IconProps): ReactElement | null => {
  const { part, floating, movable } = rest;
  const { holder, lost, changes } = useSnapshot(part);
  const noticed = useRead((s) => s.getNotice() === part) ?? false;
  const all = Lens.useKey() === "controls";
  // The count of changes whose glow ended, so an icon that hides and shows again does
  // not glow for an old change.
  const [settled, setSettled] = useState(0);
  if (concealed && !all && !noticed) return null;
  const shown = (
    <Shown
      {...rest}
      holder={holder}
      lost={lost}
      noticed={noticed}
      changes={changes > settled ? changes : 0}
      onSettled={() => setSettled(changes)}
    />
  );
  if (concealed || all || movable || holder != null) return shown;
  // An icon in a slot keeps its room, so the items beside it hold still.
  return floating ? null : <div className={CSS.BE("control-icon", "room")} />;
};

/** Focus keeps only the parts of the legend line under the pointer bright. */
export const Focus = (): null => {
  Lens.useFocus(useRead((s) => s.getFocus()) ?? null);
  return null;
};
