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
import { triggerReflow } from "@synnaxlabs/lyra/util";
import { type dimensions, location } from "@synnaxlabs/x";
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
  // Locks every resize handle (edges included) to aspect ratio, so vertical
  // edges also drive width. Use for single-dimension symbols (circle, polygon).
  keepAspectRatio?: boolean;
  // Restricts which resize handles render. Defaults to all eight.
  resizeHandles?: (ControlLinePosition | ControlPosition)[];
  // Fires once when a resize drag begins, with the node's starting dimensions.
  onResizeStart?: (dimensions: dimensions.Dimensions) => void;
  // The least height that a resize leaves the node's box. Defaults to React Flow's 10.
  minHeight?: number;
  /**
   * inset is how far the body draws inside the node's box on each side, in pixels, as
   * a symbol drawn smaller than the box it keeps does. Items sit around the body as
   * drawn. Absent, the body fills the box.
   */
  inset?: Record<location.Outer, number>;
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
): Pick<GridProps, "keepAspectRatio" | "onResizeStart" | "onResize"> => {
  const start = useRef({ width: 1, scale: 1 });
  return {
    keepAspectRatio: true,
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
): Pick<GridProps, "resizeHandles" | "onResizeStart" | "onResize"> => {
  const start = useRef({ width: 0, inlineSize });
  return {
    resizeHandles: INLINE_RESIZE_HANDLES,
    onResizeStart: ({ width }) => {
      start.current = { width, inlineSize };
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

const roundDimensions = (width: number, height: number): dimensions.Dimensions => ({
  width: Math.round(width),
  height: Math.round(height),
});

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
  const [draggingOver, setDraggingOver] = useState(false);
  const canDrop = Haul.canDropOfType(haulType);
  const itemsRef = useSyncedRef(items);
  const { startDrag, onDragEnd, ...dropProps } = Haul.useDragAndDrop({
    type: haulType,
    canDrop,
    onDrop: ({ items }) => {
      setDraggingOver(false);
      return items;
    },
    onDragOver: (props: Haul.OnDragOverProps) => {
      setDraggingOver(canDrop(props));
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
  const isDragging = canDrop(Haul.useDraggingState());
  const filtered = items.filter((i) => i.location === loc);
  return (
    <Flex.Box
      direction={location.direction(loc)}
      className={CSS.cls(
        CSS.BE("grid", "item"),
        CSS.loc(loc),
        CSS.dropRegion(isDragging),
        draggingOver && CSS.B("dragging-over"),
        isDragging && CSS.B("dragging"),
      )}
      onDragLeave={() => setDraggingOver(false)}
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

interface ResizeControlsProps extends Pick<
  GridProps,
  "keepAspectRatio" | "resizeHandles" | "onResizeStart" | "minHeight" | "nodeKey"
> {
  onResize: NonNullable<GridProps["onResize"]>;
}

// React Flow drops a resize's listeners without calling onResizeEnd when its controls
// unmount, so the drag report and the cursor overlay end with the controls.
const ResizeControls = ({
  keepAspectRatio = false,
  resizeHandles,
  onResizeStart,
  onResize,
  minHeight,
  nodeKey,
}: ResizeControlsProps): ReactElement => {
  const [cursor, setCursor] = useState<string | null>(null);
  const drag = Cursor.useDragReport();
  const { shiftResize } = Diagram.useContext();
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
          keepAspectRatio={keepAspectRatio || corner}
          minHeight={minHeight}
          onResizeStart={(_, { width, height }) => {
            setCursor(shown);
            drag.onStart();
            onResizeStart?.(roundDimensions(width, height));
          }}
          onResizeEnd={() => {
            setCursor(null);
            drag.onEnd();
            shiftResize(nodeKey, null);
          }}
          onResize={(_, { width, height }) => {
            const given = roundDimensions(width, height);
            const taken = onResize(given) ?? given;
            // React Flow places a node resized from its top or left by its own box.
            const shift = {
              x: position.includes("left") ? given.width - taken.width : 0,
              y: position.includes("top") ? given.height - taken.height : 0,
            };
            shiftResize(nodeKey, shift.x === 0 && shift.y === 0 ? null : shift);
          }}
        />
      ))}
      {cursor != null &&
        createPortal(
          <div className={RESIZE_OVERLAY_CLASS} style={{ cursor }} />,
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
  minHeight,
  nodeKey,
  orientation = "left",
  inset,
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
  const style: CSSProperties | undefined =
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
          size="tiny"
          variant="filled"
          onClick={handleRotate}
        >
          <Icon.Rotate />
        </Button.Button>
      )}
      {editable && !locked && onResize != null && (
        <ResizeControls
          keepAspectRatio={keepAspectRatio}
          resizeHandles={resizeHandles}
          onResizeStart={onResizeStart}
          onResize={onResize}
          minHeight={minHeight}
          nodeKey={nodeKey}
        />
      )}
      <div ref={bodyRef} className={DRAG_HANDLE_CLASS}>
        {body}
      </div>
    </>
  );
};
