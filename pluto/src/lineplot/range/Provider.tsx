// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/lineplot/range/Provider.css";

import type { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useSyncedRef, useUniqueKey } from "@synnaxlabs/lyra/hooks";
import { Menu } from "@synnaxlabs/lyra/menu";
import { type ReactElement, useEffect, useRef } from "react";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { lineplot } from "@/lineplot/aether";
import { useContext, useGridEntry } from "@/lineplot/Frame";
import { range } from "@/lineplot/range/aether";
import { Canvas } from "@/vis/canvas";

/** The props of the menu of a range in the strip. */
export interface MenuProps extends range.SelectedState {
  /** Whether the plot is zoomed to the range. */
  zoomed: boolean;
  /** Zooms the plot to the range, or back to the view before it when zoomed. */
  onZoom: () => void;
}

export interface ProviderProps extends Aether.ComponentProps {
  visible?: boolean;
  /** True when a click on the strip does not open a break, as on an axis with none. */
  breaksDisabled?: boolean;
  /** Called with whether the strip shows ranges, and with false when it unmounts. */
  onHasAnnotationsChange?: (hasAnnotations: boolean) => void;
  menu?: Component.RenderProp<MenuProps>;
}

export const Provider = ({
  aetherKey,
  menu,
  visible = true,
  breaksDisabled = false,
  onHasAnnotationsChange,
  ...rest
}: ProviderProps): ReactElement => {
  const cKey = useUniqueKey(aetherKey);
  const { toggleZoom, whenPicked, openBreak, zoomedKey } = useContext("Range.Provider");
  const reported = useRef(false);
  const onHasAnnotationsChangeRef = useSyncedRef(onHasAnnotationsChange);
  const [{ path }, { hovered }, setState] = Aether.use({
    aetherKey: cKey,
    type: range.Provider.TYPE,
    schema: range.providerStateZ,
    initialState: {
      ...rest,
      visible,
      menuOpen: false,
      hovered: null,
      count: 0,
    },
    onAetherChange: ({ count }: range.ProviderState) => {
      reported.current = count > 0;
      onHasAnnotationsChange?.(count > 0);
    },
  });
  useEffect(
    () => () => {
      if (reported.current) onHasAnnotationsChangeRef.current?.(false);
    },
    [onHasAnnotationsChangeRef],
  );
  useEffect(() => {
    setState((s) => ({ ...s, visible }));
  }, [visible, setState]);

  const gridStyle = useGridEntry(
    {
      key: `${range.Provider.TYPE}-${cKey}`,
      loc: "top",
      order: lineplot.frame.STRIP_ORDER,
    },
    "Range.Provider",
  );

  const menuProps = Menu.useContextMenu();
  useEffect(() => {
    setState((s) => ({ ...s, menuOpen: menuProps.visible }));
  }, [menuProps.visible, setState]);

  const pointerRef = Canvas.usePointer(path);

  return (
    <Menu.ContextMenu
      {...menuProps}
      menu={() => {
        if (menu == null || hovered == null) return null;
        return menu({
          ...hovered,
          zoomed: zoomedKey === hovered.key,
          onZoom: () => toggleZoom(hovered.key, hovered.viewport),
        });
      }}
    >
      <Flex.Box
        ref={pointerRef}
        style={gridStyle}
        onContextMenu={menuProps.open}
        className={CSS.cls(
          CSS.B("lineplot-range-provider"),
          hovered != null && CSS.M("hovered"),
          menuProps.className,
        )}
        onClick={() =>
          whenPicked((picked) => {
            if (picked?.variant === "range")
              toggleZoom(picked.range.key, picked.range.viewport);
            // A break band runs through the strip, so a click on it opens the break.
            else if (!breaksDisabled && picked?.variant === "break")
              openBreak(picked.lower);
          })
        }
      />
    </Menu.ContextMenu>
  );
};
