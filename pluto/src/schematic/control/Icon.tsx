// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/control/Icon.css";

import { Icon as LyraIcon } from "@synnaxlabs/lyra/icon";
import type { location } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { CSS } from "@/css";
import { useSpot } from "@/schematic/control/placementStore";
import { Lens } from "@/schematic/lens";
import { Tooltip } from "@/schematic/tooltip";
import { Control } from "@/telem/control";
import { Diagram } from "@/vis/diagram";

export const ICON_CLASS = CSS.B("symbol-control-icon");

const SCALE = CSS.variable("control-icon-scale");

export interface IconProps extends Pick<Control.Parts.IconProps, "part" | "style"> {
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
  className?: string;
}

/**
 * Icon shows who has control of a symbol, and a click on it takes or returns control of
 * only that symbol. It hides while nobody has control, except in the Controls lens.
 * While a person edits, it shows where it sits and not who has control, on a symbol
 * whose items a person can move and wherever a person placed it. A click then selects
 * the symbol.
 */
export const Icon = ({
  part,
  side,
  floating,
  movable,
  concealed,
  className,
  style,
  ...rest
}: IconProps): ReactElement | null => {
  const { editable } = Diagram.useContext();
  const { scale, spot } = useSpot(part);
  const all = Lens.useKey() === "controls";
  Tooltip.useHidden(
    Control.Parts.useRead((s) => s.getPointed() === part || s.getNotice() === part) ??
      false,
  );
  const vars: CSSProperties = { ...style, [SCALE]: scale };
  if (floating && spot != null) {
    vars.left = spot.x;
    vars.top = spot.y;
  }
  const iconClass = CSS.cls(
    ICON_CLASS,
    CSS.loc(side),
    floating && CSS.BM("symbol-control-icon", spot == null ? "below" : "floating"),
    !floating && concealed && CSS.BM("symbol-control-icon", "outside"),
    className,
  );
  if (editable) {
    if (concealed || (floating && !movable)) return null;
    return (
      <Control.Parts.HolderButton
        holder={null}
        aria-label="Control icon"
        propagateClick
        className={iconClass}
        style={vars}
        {...rest}
      >
        <LyraIcon.Control className={CSS.BE("symbol-control-icon", "glyph")} />
      </Control.Parts.HolderButton>
    );
  }
  return (
    <Control.Parts.Icon
      part={part}
      persistent={all}
      concealed={concealed && !all}
      room={!floating}
      className={iconClass}
      style={vars}
      {...rest}
    />
  );
};
