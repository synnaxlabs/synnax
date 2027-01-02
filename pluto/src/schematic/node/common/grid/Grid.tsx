// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/grid/grid.css";

import type { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { context } from "@synnaxlabs/lyra/context";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { useMemoEach } from "@synnaxlabs/lyra/memo";
import { Tooltip as LyraTooltip } from "@synnaxlabs/lyra/tooltip";
import { dimensions, location, xy } from "@synnaxlabs/x";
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
  type ComponentPropsWithRef,
  createContext,
  type CSSProperties,
  type FC,
  isValidElement,
  type PointerEvent,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  use,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";

import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import type { Custom } from "@/schematic/node/common/custom";
import { Hints } from "@/schematic/node/common/grid/Hints";
import {
  BESIDE_CLASS,
  ITEM_ATTRIBUTE,
  usePlaceDrag,
} from "@/schematic/node/common/grid/placeDrag";
import { Places } from "@/schematic/node/common/places";
import { Tooltip } from "@/schematic/tooltip";
import { Diagram } from "@/vis/diagram";

interface ElementProps {
  style?: CSSProperties;
  className?: string;
  [ITEM_ATTRIBUTE]?: string;
  onPointerDown?: (e: PointerEvent<HTMLElement>) => void;
}

type ItemElement = ReactElement<ElementProps>;

export interface ItemProps extends Places.Placeable {
  children: ItemElement;
}

/** Whether a selected symbol shows its edit controls: resize, rotate, and lock. */
export const [ControlsContext, useControlsContext] = context.create<boolean>({
  defaultValue: true,
  displayName: "Schematic.Node.Grid.ControlsContext",
});

const TAG = Symbol.for("pluto.grid.item");

const tag = <T,>(component: T): T => {
  (component as unknown as Record<symbol, true>)[TAG] = true;
  return component;
};

export { DropScope } from "@/schematic/node/common/grid/DropScope";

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

export const Readout = ({
  anchor,
  label,
}: {
  anchor: HTMLElement;
  label: string;
}): ReactElement => (
  <LyraTooltip.Frame anchor={anchor}>
    <Tooltip.ReadoutText label={label} />
  </LyraTooltip.Frame>
);

export interface GridProps extends PropsWithChildren<{}> {
  editable: boolean;
  nodeKey: string;
  orientation?: location.Outer;
  onRotate?: (params: { orientation: location.Outer }) => void;
  mirrored?: boolean;
  /** places is where a person moved the items. */
  places?: schematic.Places;
  onPlacesChange?: (next: { places: schematic.Places }) => void;
  /** inside lists the items that the body can hold inside its drawing. */
  inside?: Places.Inside;
  /** allowRotate is false for a body that stays still, whose items keep to the sides of
   * the screen. */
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
  /** scale is the room of a scale drawn beside the body. The items on its side make
   * room for it, and lines and frames count it as a part of the symbol. */
  scale?: Places.Scale;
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
// measure returns the inline size that the symbol draws, when its content can widen it.
export const useInlineResize = (
  inlineSize: number,
  onChange: (inlineSize: number) => void,
  measure?: () => number,
): Pick<GridProps, "resizeHandles" | "onResizeStart" | "onResize" | "resizeValue"> => {
  const start = useRef({ width: 0, inlineSize });
  return {
    resizeHandles: INLINE_RESIZE_HANDLES,
    resizeValue: { label: "Width", value: inlineSize },
    onResizeStart: ({ width }) => {
      start.current = { width, inlineSize: measure?.() ?? inlineSize };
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
// The room of a scale beside the body, which places the items on its side.
const SCALE_GAP = CSS.variable("grid-scale-gap");
const SCALE_WIDTH = CSS.variable("grid-scale-width");
const SCALE_END = CSS.variable("grid-scale-end");

/** SlotValue is where an item draws. */
export interface SlotValue {
  /** side is the side of the screen that the item sits on. */
  side: location.Location;
  /** layout changes when the item can move without a change of size. */
  layout: string;
  /** floating is true for an item that is on no side, which places itself. */
  floating: boolean;
}

const SlotContext = createContext<SlotValue>({
  side: "bottom",
  layout: "",
  floating: false,
});
SlotContext.displayName = "Grid.SlotContext";

/** useSlot returns where the item that holds the caller draws. */
export const useSlot = (): SlotValue => use(SlotContext);

// The edge of an item that has room for a part beside it.
const FreeEdgeContext = createContext<location.Outer>("left");
FreeEdgeContext.displayName = "Grid.FreeEdgeContext";

/**
 * Beside holds a part of an item, such as a badge, at the edge of the item that faces
 * neither the body nor another item. It takes no room, so a part that comes or goes
 * moves nothing.
 */
export const Beside = ({
  className,
  ...rest
}: ComponentPropsWithRef<"div">): ReactElement => (
  <div
    className={CSS.cls(BESIDE_CLASS, CSS.loc(use(FreeEdgeContext)), className)}
    {...rest}
  />
);

type Side = Places.Side<ItemProps>;

type StartDrag = (e: PointerEvent<HTMLElement>, itemKey: string) => void;

interface SlotProps {
  side: Side;
  layout: string;
  /** landing are the items as they sit after a release. */
  landing: Places.Sides;
  /** scaled is true for the side that a scale stands on. */
  scaled: boolean;
  /** onDrag starts a drag of an item. Undefined while the items stay in place. */
  onDrag?: StartDrag;
  /** held is the key of the item that a person drags. */
  held?: string;
  style?: CSSProperties;
}

const isAcross = (side: location.Location): boolean =>
  side === "top" || side === "bottom";

// A stack beside the body lines up on its edge that faces the body.
const flexOf = ({
  side,
  direction,
  align,
}: Side): Pick<Flex.BoxProps, "align" | "justify"> => {
  if (isAcross(side) === (direction === "y")) return { align, justify: "center" };
  if (isAcross(side) || side === "center") return { align: "center", justify: align };
  return { align: side === "left" ? "end" : "start", justify: align };
};

const nudgeStyle = (nudge: xy.XY): CSSProperties =>
  xy.equals(nudge, xy.ZERO) ? {} : { translate: `${nudge.x}px ${nudge.y}px` };

interface PlacedItemProps
  extends xy.XY, Pick<ItemProps, "itemKey">, Pick<SlotProps, "onDrag"> {
  children: ItemElement;
  freeEdge: location.Outer;
  held: boolean;
  /** handle makes a drag on the item move the symbol while the item stays in place. */
  handle: boolean;
  /** waiting hides the item while the others move. */
  waiting?: boolean;
}

// PlacedItem keeps its element while its props stay the same, so a live value does not
// draw the item again.
const PlacedItem = ({
  x,
  y,
  itemKey,
  freeEdge,
  held,
  onDrag,
  handle,
  waiting = false,
  children,
}: PlacedItemProps): ReactElement => {
  const props: ElementProps = {
    style: { ...children.props.style, ...nudgeStyle({ x, y }) },
  };
  if (onDrag != null) {
    props.className = CSS.cls(
      children.props.className,
      CSS.BE("grid", "movable"),
      Cursor.DRAG_CLASS,
      "nodrag",
      "nopan",
      held && CSS.M("held"),
      waiting && CSS.BE("grid", "waiting"),
    );
    props[ITEM_ATTRIBUTE] = itemKey;
    props.onPointerDown = (e) => onDrag(e, itemKey);
  } else if (handle)
    props.className = CSS.cls(children.props.className, DRAG_HANDLE_CLASS);
  return (
    <FreeEdgeContext value={freeEdge}>{cloneElement(children, props)}</FreeEdgeContext>
  );
};

const Slot = ({
  side,
  layout,
  landing,
  scaled,
  onDrag,
  held,
  style,
}: SlotProps): ReactElement | null => {
  if (side.items.length === 0) return null;
  return (
    <SlotContext value={{ side: side.side, layout, floating: false }}>
      <Flex.Box
        direction={side.direction}
        className={CSS.cls(
          CSS.BE("grid", "item"),
          CSS.loc(side.side),
          Places.isLaidOut(side) && CSS.BEM("grid", "item", "laid-out"),
          side.align !== "center" && CSS.BEM("grid", "item", side.align),
          scaled && CSS.BEM("grid", "item", "scaled"),
        )}
        gap="tiny"
        style={style}
        {...flexOf(side)}
      >
        {side.items.map(({ item: { itemKey, children }, nudge }) => (
          <PlacedItem
            key={itemKey}
            itemKey={itemKey}
            x={nudge.x}
            y={nudge.y}
            freeEdge={Places.freeEdge(landing, itemKey)}
            held={held === itemKey}
            onDrag={onDrag}
            handle={side.side === "center"}
          >
            {children}
          </PlacedItem>
        ))}
      </Flex.Box>
    </SlotContext>
  );
};

interface FloatProps extends Pick<SlotProps, "layout" | "landing" | "onDrag" | "held"> {
  item: ItemProps;
  offset?: xy.XY;
  waiting: boolean;
}

const Float = ({
  item,
  layout,
  landing,
  onDrag,
  held,
  offset: { x, y } = xy.ZERO,
  waiting,
}: FloatProps): ReactElement => {
  const { itemKey, location: side, children } = item;
  return (
    <SlotContext value={{ side, layout, floating: true }}>
      <PlacedItem
        itemKey={itemKey}
        x={x}
        y={y}
        freeEdge={Places.freeEdge(landing, itemKey)}
        held={held === itemKey}
        onDrag={onDrag}
        handle={false}
        waiting={waiting}
      >
        {children}
      </PlacedItem>
    </SlotContext>
  );
};

const SIDES: location.Location[] = ["top", "bottom", "left", "right", "center"];
const NOTHING: Places.Inside = [];
const NO_PLACES: schematic.Places = { items: [], sides: [] };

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
  inside = NOTHING,
  onRotate,
  onResize,
  onResizeStart,
  keepAspectRatio = false,
  resizeHandles,
  resizeValue,
  minHeight,
  nodeKey,
  orientation = "left",
  mirrored = false,
  places = NO_PLACES,
  onPlacesChange,
  place,
  foot,
  scale,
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
  const frame = allowRotate ? { orientation, mirrored } : Places.UPRIGHT;
  const stored = Places.arrange(items, places, frame, inside);
  const placement = place?.(1);
  const inset = placement?.inset;
  const bodyStyle: CSSProperties | undefined =
    inset == null && foot == null && scale == null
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
          ...(scale == null
            ? {}
            : {
                [SCALE_GAP]: `${scale.gap}px`,
                [SCALE_WIDTH]: `${scale.width}px`,
                [SCALE_END]: `${Places.SCALE_END}px`,
              }),
        };
  const style = placement?.effects ? undefined : bodyStyle;
  const insets =
    inset == null ? "" : `${inset.top} ${inset.right} ${inset.bottom} ${inset.left}`;
  const scaled = scale == null ? "" : `${scale.side} ${scale.gap} ${scale.width}`;
  const bodyLayout = `${orientation}|${insets}|${foot ?? 0}|${scaled}`;
  // A lock makes a symbol not draggable, so its items stay in place, and its
  // rotate and resize controls hide.
  const locked = useNodesStore((s) => s.nodeLookup.get(nodeKey)?.draggable === false);
  const movable = editable && !locked && onPlacesChange != null;
  const { sides, landing, resting, offsets, hints, held, moving, startDrag } =
    usePlaceDrag({
      nodeKey,
      bodyRef,
      movable,
      items,
      sides: stored,
      places,
      frame,
      inside,
      inset,
      foot,
      scale,
      onChange: (next) => onPlacesChange?.({ places: next }),
    });
  const slots = `${bodyLayout}|${Places.layoutKey(sides)}`;
  const floats = items.filter(
    ({ floating, itemKey }) => floating === true && !Places.holds(sides, itemKey),
  );
  // Lines keep their way around the items until they rest.
  const layout = `${bodyLayout}|${Places.layoutKey(resting)}`;
  Keepout.useReport(nodeKey, bodyRef, layout);
  const handleRotate = () =>
    onRotate?.({ orientation: location.rotate(orientation, "clockwise") });
  const adjustable = useControlsContext() && editable && !locked;
  const controls = adjustable && onResize != null && (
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
  const onDrag = movable ? startDrag : undefined;
  return (
    <>
      {hints != null && <Hints {...hints} />}
      {SIDES.map((side) => (
        <Slot
          key={side}
          side={sides[side]}
          layout={slots}
          landing={landing}
          scaled={scale?.side === side}
          onDrag={onDrag}
          held={held}
          style={style}
        />
      ))}
      {floats.map((item) => (
        <Float
          key={item.itemKey}
          item={item}
          layout={slots}
          landing={landing}
          onDrag={onDrag}
          held={held}
          offset={offsets.get(item.itemKey)}
          waiting={moving != null && moving !== item.itemKey}
        />
      ))}
      {adjustable && allowRotate && (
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
        {scale != null && (
          <div className={CSS.cls(Keepout.SCALE_CLASS, CSS.loc(scale.side))} />
        )}
      </div>
    </>
  );
};
