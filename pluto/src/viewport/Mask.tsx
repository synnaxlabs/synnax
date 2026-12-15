// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/viewport/Mask.css";

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { box } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement, Ref } from "react";

import { CSS } from "@/css";
import type { Mode, UseReturn } from "@/viewport/use";

type DivProps = React.DetailedHTMLProps<
  React.HTMLAttributes<HTMLDivElement>,
  HTMLDivElement
>;

export interface MaskProps
  extends
    Omit<UseReturn, "ref">,
    Omit<DivProps, "onDragStart" | "onDragEnd" | "onDrag" | "ref" | "onDoubleClick"> {
  ref?: Ref<HTMLDivElement>;
}

const MODE_CURSORS: Record<Mode, CSSProperties["cursor"]> = {
  select: "pointer",
  zoom: "crosshair",
  pan: "grab",
  zoomReset: "crosshair",
  click: "pointer",
  cancel: "default",
};

/**
 * Draws the viewport's selection and cursor. While a drag is in progress or a mask is
 * shown, it provides the cancel command to the enclosing shortcut area.
 */
export const Mask = ({
  className,
  mode,
  maskBox,
  cancel,
  cancelable,
  children,
  style,
  ...rest
}: MaskProps): ReactElement | null => {
  const containerStyle: CSSProperties = { cursor: MODE_CURSORS[mode], ...style };
  const selectionStyle: CSSProperties = {
    ...box.css(maskBox),
    display: box.areaIsZero(maskBox) ? "none" : "block",
  };
  return (
    <div
      className={CSS.cls(CSS.noSelect, CSS.BE("viewport-mask", "container"), className)}
      style={containerStyle}
      {...rest}
    >
      <div style={selectionStyle} className={CSS.BE("viewport-mask", "selection")} />
      {cancelable && (
        <Shortcut.Handler command={Shortcut.CANCEL_COMMAND} onRun={cancel} />
      )}
      {children}
    </div>
  );
};
