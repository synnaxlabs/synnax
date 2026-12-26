// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/DimensionGrips.css";

import { schematic } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Tooltip as LyraTooltip } from "@synnaxlabs/lyra/tooltip";
import { box, direction, xy } from "@synnaxlabs/x";
import {
  Position,
  useNodesStore,
  useOptionsStore,
  useViewportStore,
} from "@xyflow/react";
import { type ReactElement, useEffect, useRef, useState } from "react";

import { CSS } from "@/css";
import { Grid } from "@/schematic/node/common/grid";
import { Handle } from "@/schematic/node/common/handle";
import type { Dimension } from "@/schematic/node/symbol/dimensions";
import {
  beginEdit,
  type Edit,
  type Measurement,
  measurementsOf,
} from "@/schematic/node/symbol/measurements";
import {
  useConfigs,
  useParentOf,
  usePinned,
  useSingleDispatch,
} from "@/schematic/queries";
import { Tooltip } from "@/schematic/tooltip";
import { Diagram } from "@/vis/diagram";

interface Target extends Measurement {
  grip: Dimension;
  config: schematic.SymbolNodeConfig;
}

interface GripProps {
  target: Target;
  others: Target[];
  highlighted: boolean;
  onHover: (key?: Dimension["key"]) => void;
}

const Grip = ({
  target,
  others,
  highlighted,
  onHover,
}: GripProps): ReactElement | null => {
  const {
    key,
    grip,
    config: { orientation, mirrored },
    scale,
  } = target;
  const node = useNodesStore((s) => s.nodeLookup.get(key));
  const [dx, dy, zoom] = useViewportStore((s) => s.transform);
  const dispatch = useSingleDispatch();
  const side = Handle.smart(
    grip.axis === "x" ? (mirrored ? "left" : "right") : "bottom",
    orientation,
  );
  const horizontal = direction.construct(side) === "x";
  const sign = side === Position.Left || side === Position.Top ? -1 : 1;
  const drag = useRef<Edit | null>(null);
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const dragging = anchor != null;
  const move = (distance: number): void => {
    if (drag.current == null) return;
    const actions = drag.current(distance, true).updates.flatMap(schematic.setChanged);
    if (actions.length > 0) dispatch(actions);
  };
  const finish = (canceled: boolean): void => {
    if (canceled) move(0);
    drag.current = null;
    setAnchor(null);
    onHover();
  };
  useEffect(() => {
    if (!dragging) return;
    const handleKey = (e: KeyboardEvent): void => {
      if (e.key !== "Escape") return;
      e.stopPropagation();
      finish(true);
    };
    window.addEventListener("keydown", handleKey, true);
    return () => window.removeEventListener("keydown", handleKey, true);
  }, [dragging, finish]);
  const start = Cursor.useDrag({
    preventDefault: true,
    onStart: (_, el) => {
      drag.current = beginEdit([target, ...others]);
      setAnchor(el);
      onHover(grip.key);
    },
    onMove: (b) => {
      const { signedWidth, signedHeight } = box.signedDims(b);
      move((sign * (horizontal ? signedWidth : signedHeight) * grip.multiplier) / zoom);
    },
    onEnd: (_, e) => finish(e.type === "pointercancel"),
  });
  if (node?.measured.width == null || node.measured.height == null) return null;
  // The drawing sits one pixel inside its node. Turn in the saved frame, even for
  // a shaft or an impeller that reaches outside it.
  const { width, height } = node.measured;
  const turned = direction.construct(orientation) === "y";
  const left = (1 + grip.at.x * scale) / (turned ? height : width);
  const top = (1 + grip.at.y * scale) / (turned ? width : height);
  const at = Handle.adjust(top * 100, (mirrored ? 1 - left : left) * 100, orientation);
  const { x, y } = node.internals.positionAbsolute;
  const label = Grid.resizeLabel(target);
  return (
    <LyraTooltip.Dialog hide={dragging}>
      <Tooltip.ReadoutText label={label} />
      <div
        className={CSS.cls(
          CSS.B("dimension-grip"),
          Cursor.DRAG_CLASS,
          "nodrag",
          "nopan",
          highlighted && CSS.BM("dimension-grip", "highlighted"),
        )}
        data-dimension-node={key}
        data-dimension={grip.key}
        aria-label={label}
        style={{
          left: dx + zoom * (x + (width * at.left) / 100),
          top: dy + zoom * (y + (height * at.top) / 100),
          cursor: horizontal ? "ew-resize" : "ns-resize",
        }}
        onPointerEnter={() => onHover(grip.key)}
        onPointerLeave={() => {
          if (!dragging) onHover();
        }}
        onPointerDown={start}
      >
        {dragging && <Grid.Readout anchor={anchor} label={label} />}
      </div>
    </LyraTooltip.Dialog>
  );
};

const Handles = ({ targets }: { targets: Target[] }): ReactElement => {
  const domNode = useOptionsStore((s) => s.domNode);
  const [hovered, setHovered] = useState<string>();
  const [field, setField] = useState<Dimension["key"]>();
  useEffect(() => {
    if (domNode == null) return;
    const handleMove = (e: PointerEvent): void => {
      if (e.buttons !== 0 || !(e.target instanceof Element)) return;
      if (e.target.closest("[data-dimension-node]") != null) return;
      const item =
        e.target.closest(Diagram.BOX_SELECTOR) != null
          ? Diagram.itemUnder(xy.construct(e))
          : e.target.closest(Diagram.ITEM_SELECTOR);
      setHovered(item?.getAttribute("data-id") ?? undefined);
    };
    const handleLeave = (e: PointerEvent): void => {
      if (e.buttons === 0) setHovered(undefined);
    };
    domNode.addEventListener("pointermove", handleMove);
    domNode.addEventListener("pointerleave", handleLeave);
    return () => {
      domNode.removeEventListener("pointermove", handleMove);
      domNode.removeEventListener("pointerleave", handleLeave);
    };
  }, [domNode]);
  const byField = Map.groupBy(targets, (t) => t.field);
  return (
    <>
      {targets.map((target) => {
        const highlighted = target.key !== hovered;
        if (highlighted && field !== target.field) return null;
        return (
          <Grip
            key={`${target.key}:${target.field}`}
            target={target}
            others={
              highlighted
                ? []
                : byField.get(target.field)!.filter((t) => t.key !== target.key)
            }
            highlighted={highlighted}
            onHover={setField}
          />
        );
      })}
    </>
  );
};

export const DimensionGrips = ({
  selected,
}: {
  selected: string[];
}): ReactElement | null => {
  const configs = useConfigs({ keys: selected });
  const pinned = usePinned();
  const parentOf = useParentOf();
  const tubesOf = Handle.useAllTubes();
  const targets = measurementsOf(configs, tubesOf).filter(
    (t): t is Target =>
      t.grip != null && !pinned.has(t.key) && !configs.has(parentOf.get(t.key) ?? ""),
  );
  return targets.length === 0 ? null : <Handles targets={targets} />;
};
