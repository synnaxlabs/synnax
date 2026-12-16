// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/grid/grid.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { useMemoEach } from "@synnaxlabs/lyra/memo";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { triggerReflow } from "@synnaxlabs/lyra/util";
import { dimensions, location } from "@synnaxlabs/x";
import {
  type ControlLinePosition,
  type ControlPosition,
  NodeResizeControl,
  ResizeControlVariant,
  useNodesStore,
} from "@xyflow/react";
import {
  Children,
  cloneElement,
  type CSSProperties,
  type DragEvent,
  type FC,
  Fragment,
  isValidElement,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";

import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import type { Custom } from "@/schematic/node/common/custom";
import { Diagram } from "@/vis/diagram";

type DraggableElement = ReactElement<{
  style?: CSSProperties;
  draggable?: boolean;
  onDragStart?: (e: DragEvent<HTMLElement>) => void;
  onDragEnd?: (e: DragEvent<HTMLElement>) => void;
}>;

export interface ItemProps {
  itemKey: string;
  location: location.Location;
  /** fixed keeps the item in its location, so an edit cannot drag it. */
  fixed?: boolean;
  onLocationChange?: (loc: location.Location) => void;
  children: DraggableElement;
}

const TAG = Symbol.for("pluto.grid.item");

const tag = <T,>(component: T): T => {
  (component as unknown as Record<symbol, true>)[TAG] = true;
  return component;
};

export const Item: FC<ItemProps> = tag(({ children }) => children);

export const createItem = <P extends {}>(component: FC<P>): FC<P> => tag(component);

// An item component is a pure function of its props, so the same props make the same
// item.
const resolveItem = (child: ReactElement): ItemProps | null => {
  if (child.type === Item) return child.props as ItemProps;
  const rendered = (child.type as (props: unknown) => ReactNode)(child.props);
  return isValidElement(rendered) && rendered.type === Item
    ? (rendered.props as ItemProps)
    : null;
};

const isItem = (child: ReactNode): child is ReactElement =>
  isValidElement(child) &&
  (child.type as unknown as Record<symbol, true>)?.[TAG] === true;

const keyOf = (child: ReactElement): string => String(child.key);

// A keyed copy keeps the props of its element.
const sameProps = (a: ReactElement, b: ReactElement): boolean =>
  a.type === b.type && a.props === b.props;

type ResizeValue =
  dimensions.Dimensions | { label: string; value: number; unit?: "%" | "px" };

export const resizeLabel = (value: ResizeValue): string => {
  if ("width" in value)
    return `${Math.round(value.width)} × ${Math.round(value.height)} px`;
  return `${value.label} · ${Math.round(value.value)}${value.unit === "%" ? "%" : " px"}`;
};

export const ReadoutText = ({ label }: { label: string }): ReactElement => (
  <Text.Text level="small" variant="numeric" color={11}>
    {label}
  </Text.Text>
);

export const Readout = ({
  anchor,
  label,
}: {
  anchor: HTMLElement;
  label: string;
}): ReactElement => (
  <Tooltip.Frame anchor={anchor}>
    <ReadoutText label={label} />
  </Tooltip.Frame>
);

export interface GridProps extends PropsWithChildren<{}> {
  editable: boolean;
  nodeKey: string;
  orientation?: location.Outer;
  onRotate?: (params: { orientation: location.Outer }) => void;
  allowCenter?: boolean;
  allowRotate?: boolean;
  // Returns the box the node takes, when it is not the one the resize gives it, so a
  // resize from the top or the left keeps the far edge of that box in place.
  onResize?: (dimensions: dimensions.Dimensions) => dimensions.Dimensions | void;
  /** The size shown in the inspector, which can differ from the handle bounds. */
  resizeValue?: ResizeValue;
  // Locks every resize handle (edges included) to aspect ratio, so vertical
  // edges also drive width. Use for single-dimension symbols (circle, polygon).
  keepAspectRatio?: boolean;
  // Restricts which resize handles render. Defaults to all eight.
  resizeHandles?: (ControlLinePosition | ControlPosition)[];
  // Fires once when a resize drag begins, with the node's starting dimensions.
  onResizeStart?: (dimensions: dimensions.Dimensions) => void;
  // The least height that a resize leaves the node's box. Defaults to React Flow's 10.
  minHeight?: number;
  /** place positions items and edit controls around the body at a multiple of its
   * current size. A null placement means the body has no frame. */
  place?: (ratio: number) => Custom.Placement | null;
  /**
   * foot is the height of a part drawn under the body, such as a tank's supports. Items
   * beside the body center on the body above it, and items below sit under it.
   */
  foot?: number;
}

// useScaleResize returns Grid resize props that resize a symbol by its scale, using the
// ratio of the dragged width to the width at drag start, so it works for any base size.
export const useScaleResize = (
  config: { scale?: number },
  onConfigChange: (config: { scale?: number }) => void,
): Pick<
  GridProps,
  "keepAspectRatio" | "onResizeStart" | "onResize" | "resizeValue"
> => {
  const start = useRef({ width: 1, scale: 1 });
  return {
    keepAspectRatio: true,
    resizeValue: {
      label: "Scale",
      value: Math.round((config.scale ?? 1) * 100),
      unit: "%",
    },
    onResizeStart: ({ width }) => {
      start.current = { width, scale: config.scale ?? 1 };
    },
    onResize: ({ width }) =>
      onConfigChange({ scale: start.current.scale * (width / start.current.width) }),
  };
};

const INLINE_RESIZE_HANDLES: ControlLinePosition[] = ["left", "right"];
const MIN_INLINE_SIZE = 40;

// useInlineResize returns Grid resize props that change a symbol's inline size by the
// change in dragged width, so parts outside the inline size keep their own width.
export const useInlineResize = (
  inlineSize: number,
  onChange: (inlineSize: number) => void,
  drawnWidth = inlineSize,
): Pick<GridProps, "resizeHandles" | "onResizeStart" | "onResize" | "resizeValue"> => {
  const start = useRef({ width: 0, inlineSize });
  return {
    resizeHandles: INLINE_RESIZE_HANDLES,
    resizeValue: { label: "Width", value: inlineSize },
    onResizeStart: ({ width }) => {
      start.current = { width, inlineSize: drawnWidth };
    },
    onResize: ({ width }) =>
      onChange(
        Math.max(
          MIN_INLINE_SIZE,
          Math.round(start.current.inlineSize + width - start.current.width),
        ),
      ),
  };
};

const HAUL_TYPE = "schematic_grid";
export const DRAG_HANDLE_CLASS = CSS.B("drag-handle");

const RESIZE_CONTROLS: {
  position: ControlLinePosition | ControlPosition;
  variant?: ResizeControlVariant;
  keepAspectRatio?: boolean;
  cursor: "ns-resize" | "ew-resize" | "nwse-resize" | "nesw-resize";
}[] = [
  { position: "top", variant: ResizeControlVariant.Line, cursor: "ns-resize" },
  { position: "right", variant: ResizeControlVariant.Line, cursor: "ew-resize" },
  { position: "bottom", variant: ResizeControlVariant.Line, cursor: "ns-resize" },
  { position: "left", variant: ResizeControlVariant.Line, cursor: "ew-resize" },
  { position: "top-left", keepAspectRatio: true, cursor: "nwse-resize" },
  { position: "top-right", keepAspectRatio: true, cursor: "nesw-resize" },
  { position: "bottom-left", keepAspectRatio: true, cursor: "nesw-resize" },
  { position: "bottom-right", keepAspectRatio: true, cursor: "nwse-resize" },
];

const RESIZE_OVERLAY_CLASS = CSS.B("resize-overlay");

// How far the body draws inside the node's box on each side, which places each slot.
const INSET_TOP = CSS.variable("grid-inset-top");
const INSET_RIGHT = CSS.variable("grid-inset-right");
const INSET_BOTTOM = CSS.variable("grid-inset-bottom");
const INSET_LEFT = CSS.variable("grid-inset-left");
const FOOT = CSS.variable("grid-foot");

// WebKit keeps the old layout of a vertical-rl label when its slot swaps between the
// static and editable forms. Only the node lays out again, not the whole diagram.
const reflowNode = (nodeKey: string) => triggerReflow(Diagram.selectNode(nodeKey));

interface SlotProps {
  loc: location.Location;
  editable: boolean;
  nodeKey: string;
  items: ItemProps[];
  style?: CSSProperties;
}

const EditableSlot = ({ loc, nodeKey, items, style }: SlotProps) => {
  const haulType = `${nodeKey}_${HAUL_TYPE}`;
  const canDrop = Haul.canDropOfType(haulType);
  const itemsRef = useSyncedRef(items);
  const { startDrag, onDragEnd, ...dropProps } = Haul.useDragAndDrop({
    type: haulType,
    canDrop,
    onDrop: ({ items }) => items,
    onDragOver: (props: Haul.OnDragOverProps) => {
      props.items.forEach(({ key }) => {
        const item = itemsRef.current.find((i) => i.itemKey === key);
        item?.onLocationChange?.(loc);
      });
    },
  });
  const onDragStart = (event: DragEvent<HTMLElement>, itemKey: string) => {
    startDrag({
      event,
      items: [{ key: itemKey, type: haulType }],
      preview: <Haul.Copy of={event.currentTarget} />,
      anchor: "grab",
    });
    // The onDragEnd handler will not fire if the element is dragged into a
    // different grid slot before being released; this listener cleans up.
    document.addEventListener("mousemove", onDragEnd, { once: true });
  };
  const filtered = items.filter((i) => i.location === loc);
  return (
    <Flex.Box
      direction={location.direction(loc)}
      className={CSS.cls(CSS.BE("grid", "item"), CSS.loc(loc))}
      gap="tiny"
      style={style}
      {...dropProps}
    >
      {filtered.map(({ children, itemKey, fixed }) => (
        <Fragment key={itemKey}>
          {fixed === true
            ? cloneElement(children, {
                style: { ...children.props.style, cursor: "default" },
              })
            : cloneElement(children, {
                draggable: true,
                onDragStart: (e: DragEvent<HTMLElement>) => onDragStart(e, itemKey),
                onDragEnd,
                style: { ...children.props.style, cursor: "grab" },
              })}
        </Fragment>
      ))}
    </Flex.Box>
  );
};

const StaticSlot = ({ loc, items, style }: SlotProps) => {
  const filtered = items.filter((i) => i.location === loc);
  if (filtered.length === 0) return null;
  return (
    <Flex.Box
      direction={location.direction(loc)}
      className={CSS.cls(CSS.BE("grid", "item"), CSS.loc(loc))}
      gap="tiny"
      style={style}
    >
      {filtered.map(({ children, itemKey }) => (
        <Fragment key={itemKey}>{children}</Fragment>
      ))}
    </Flex.Box>
  );
};

const Zone = (props: SlotProps) =>
  props.editable ? <EditableSlot {...props} /> : <StaticSlot {...props} />;

interface Framed extends Custom.Placement {
  place: NonNullable<GridProps["place"]>;
}

interface ResizeControlsProps extends Pick<
  GridProps,
  | "keepAspectRatio"
  | "resizeHandles"
  | "onResizeStart"
  | "minHeight"
  | "nodeKey"
  | "resizeValue"
> {
  placement?: Framed;
  onResize: NonNullable<GridProps["onResize"]>;
}

const bodySize = ({ frame, inset }: Custom.Placement): dimensions.Dimensions => ({
  width: frame.width - inset.left - inset.right,
  height: frame.height - inset.top - inset.bottom,
});

// React Flow gives the drag distance as a change in frame size. A body can shrink
// by more than its frame measures, so only the body has a minimum size.
const resizeBody = (
  start: Framed,
  side: ControlPosition,
  dx: number,
  dy: number,
  minHeight?: number,
) => {
  const { width, height } = bodySize(start);
  const min = Math.min(10, width, height);
  const w = Math.max(min, side === "top" || side === "bottom" ? 0 : width + dx);
  const h = Math.max(min, side === "left" || side === "right" ? 0 : height + dy);
  // A fixed overlap or wall makes the size change by less than the scale suggests.
  // Fit the limiting side to the pointer, using the last two drawings to estimate
  // how much each step in scale moves it.
  const error = (body: dimensions.Dimensions): number =>
    Math.max((w - body.width) / width, (h - body.height) / height);
  let next: Custom.Placement = start;
  let ratio = 1;
  let remaining = error({ width, height });
  let slope = 1;
  for (let i = 0; i < 3 && Math.abs(remaining) * Math.max(width, height) > 0.05; i++) {
    const step = remaining / slope;
    if (ratio + step <= 0) break;
    const measured = start.place(ratio + step);
    if (measured == null) break;
    next = measured;
    ratio += step;
    const after = error(bodySize(next));
    slope = (remaining - after) / step;
    remaining = after;
    if (slope <= 0) break;
  }
  if (minHeight != null && ratio * start.frame.height < minHeight) {
    ratio = minHeight / start.frame.height;
    next = start.place(ratio) ?? next;
  }
  const left = side.includes("left") || side === "top";
  const top = side.includes("top") || side === "left";
  const anchor = ({ frame, inset }: Custom.Placement) => ({
    x: left ? frame.width - inset.right : inset.left,
    y: top ? frame.height - inset.bottom : inset.top,
  });
  const from = anchor(start);
  const to = anchor(next);
  return {
    dimensions: dimensions.scale(start.frame, ratio),
    shift: { x: from.x - to.x, y: from.y - to.y },
  };
};

// React Flow drops a resize's listeners without calling onResizeEnd when its controls
// unmount, so the drag report and the cursor overlay end with the controls.
const ResizeControls = ({
  keepAspectRatio = false,
  resizeHandles,
  resizeValue,
  onResizeStart,
  onResize,
  minHeight,
  nodeKey,
  placement,
}: ResizeControlsProps): ReactElement => {
  const [active, setActive] = useState<{ cursor: string; anchor: HTMLElement } | null>(
    null,
  );
  const drag = Cursor.useDragReport();
  // React Flow measures the node with its border. The symbol stores the inside size.
  const border = useRef({ width: 0, height: 0 });
  const inside = (width: number, height: number): dimensions.Dimensions => ({
    width: Math.round(width - border.current.width),
    height: Math.round(height - border.current.height),
  });
  const { setResizePosition } = Diagram.useContext();
  const start = useRef<{
    x: number;
    y: number;
    width: number;
    height: number;
    placement: Framed;
  } | null>(null);
  const setPosition = useSyncedRef(setResizePosition);
  useLayoutEffect(
    () => () => setPosition.current(nodeKey, null),
    [nodeKey, setPosition],
  );
  const controls =
    resizeHandles == null
      ? RESIZE_CONTROLS
      : RESIZE_CONTROLS.filter(({ position }) => resizeHandles.includes(position));
  return (
    <>
      {controls.map(({ position, variant, keepAspectRatio: corner, cursor: shown }) => (
        <NodeResizeControl
          key={position}
          position={position}
          variant={variant}
          keepAspectRatio={placement == null && (keepAspectRatio || corner === true)}
          minHeight={placement == null ? minHeight : -Infinity}
          minWidth={placement == null ? undefined : -Infinity}
          onResizeStart={({ sourceEvent }, { x, y, width, height }) => {
            const anchor = sourceEvent.target;
            if (anchor instanceof HTMLElement) setActive({ cursor: shown, anchor });
            drag.onStart();
            start.current =
              placement == null ? null : { x, y, width, height, placement };
            if (placement == null) {
              const node = Diagram.selectNode(nodeKey);
              border.current = {
                width: node.offsetWidth - node.clientWidth,
                height: node.offsetHeight - node.clientHeight,
              };
            }
            onResizeStart?.(placement?.frame ?? inside(width, height));
          }}
          onResizeEnd={() => {
            setActive(null);
            drag.onEnd();
            if (start.current == null) setResizePosition(nodeKey, null);
            start.current = null;
          }}
          onResize={(_, { x, y, width, height }) => {
            const origin = start.current;
            if (origin != null) {
              const resized = resizeBody(
                origin.placement,
                position,
                width - origin.width,
                height - origin.height,
                minHeight,
              );
              onResize(resized.dimensions);
              setResizePosition(nodeKey, {
                x: origin.x + resized.shift.x,
                y: origin.y + resized.shift.y,
              });
              return;
            }
            const given = inside(width, height);
            const size = {
              width: Math.max(10, given.width),
              height: Math.max(minHeight ?? 10, given.height),
            };
            const taken = onResize(size) ?? size;
            // React Flow places a node resized from its top or left by its own box.
            const shift = {
              x: position.includes("left") ? given.width - taken.width : 0,
              y: position.includes("top") ? given.height - taken.height : 0,
            };
            setResizePosition(
              nodeKey,
              shift.x === 0 && shift.y === 0
                ? null
                : { x: x + shift.x, y: y + shift.y },
            );
          }}
        />
      ))}
      {active != null && resizeValue != null && (
        <Readout anchor={active.anchor} label={resizeLabel(resizeValue)} />
      )}
      {active != null &&
        createPortal(
          <div className={RESIZE_OVERLAY_CLASS} style={{ cursor: active.cursor }} />,
          document.body,
        )}
    </>
  );
};

export const Grid: FC<GridProps> = ({
  editable,
  allowRotate = true,
  children,
  allowCenter = false,
  onRotate,
  onResize,
  onResizeStart,
  keepAspectRatio = false,
  resizeHandles,
  resizeValue,
  minHeight,
  nodeKey,
  orientation = "left",
  place,
  foot,
}) => {
  const bodyRef = useRef<HTMLDivElement>(null);
  // Position keys keep the body mounted while items come and go.
  const all = Children.toArray(children);
  const tagged = all.filter(isItem);
  // A symbol draws again on each live value, so the slots keep their items until one of
  // them changes.
  const resolved = useMemoEach(tagged, keyOf, sameProps, resolveItem);
  const items = resolved.filter((item) => item != null);
  const placed = new Set<ReactNode>(tagged.filter((_, i) => resolved[i] != null));
  const body = all.filter((child) => !placed.has(child));
  const slots = items.map((i) => `${i.itemKey}@${i.location}`).join();
  const placement = place?.(1);
  const inset = placement?.inset;
  const bodyStyle: CSSProperties | undefined =
    inset == null && foot == null
      ? undefined
      : {
          ...(inset == null
            ? {}
            : {
                [INSET_TOP]: `${inset.top}px`,
                [INSET_RIGHT]: `${inset.right}px`,
                [INSET_BOTTOM]: `${inset.bottom}px`,
                [INSET_LEFT]: `${inset.left}px`,
              }),
          ...(foot == null ? {} : { [FOOT]: `${foot}px` }),
        };
  const style = placement?.effects ? undefined : bodyStyle;
  const insets =
    inset == null ? "" : `${inset.top} ${inset.right} ${inset.bottom} ${inset.left}`;
  const layout = `${orientation}|${slots}|${insets}|${foot ?? 0}`;
  Keepout.useReport(nodeKey, bodyRef, layout);
  const prevEditable = useRef(editable);
  useLayoutEffect(() => {
    if (editable === prevEditable.current) return;
    prevEditable.current = editable;
    reflowNode(nodeKey);
  }, [editable, nodeKey]);
  // A lock makes a symbol not draggable, so its rotate and resize controls hide too.
  const locked = useNodesStore((s) => s.nodeLookup.get(nodeKey)?.draggable === false);
  const handleRotate = () =>
    onRotate?.({ orientation: location.rotate(orientation, "clockwise") });
  const controls = editable && !locked && onResize != null && (
    <ResizeControls
      keepAspectRatio={keepAspectRatio}
      resizeHandles={resizeHandles}
      resizeValue={resizeValue}
      onResizeStart={onResizeStart}
      onResize={onResize}
      minHeight={minHeight}
      nodeKey={nodeKey}
      placement={
        place == null || placement == null ? undefined : { ...placement, place }
      }
    />
  );
  return (
    <>
      <Zone
        key="top"
        loc="top"
        editable={editable}
        nodeKey={nodeKey}
        items={items}
        style={style}
      />
      <Zone
        key="bottom"
        loc="bottom"
        editable={editable}
        nodeKey={nodeKey}
        items={items}
        style={style}
      />
      <Zone
        key="left"
        loc="left"
        editable={editable}
        nodeKey={nodeKey}
        items={items}
        style={style}
      />
      <Zone
        key="right"
        loc="right"
        editable={editable}
        nodeKey={nodeKey}
        items={items}
        style={style}
      />
      {allowCenter && (
        <Zone
          loc="center"
          editable={editable}
          nodeKey={nodeKey}
          items={items}
          style={style}
        />
      )}
      {editable && !locked && allowRotate && (
        <Button.Button
          className={CSS.BE("grid", "rotate")}
          style={style}
          size="tiny"
          variant="filled"
          onClick={handleRotate}
        >
          <Icon.Rotate />
        </Button.Button>
      )}
      {placement == null && controls}
      <div ref={bodyRef} className={DRAG_HANDLE_CLASS} style={bodyStyle}>
        {placement != null && (
          <div
            className={CSS.cls(
              CSS.BE("grid", "bounds"),
              placement.padded && CSS.BEM("grid", "bounds", "padded"),
            )}
          >
            {controls}
          </div>
        )}
        {body}
      </div>
    </>
  );
};
