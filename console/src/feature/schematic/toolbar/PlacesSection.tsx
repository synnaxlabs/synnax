// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/toolbar/PlacesSection.css";

import type { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, OS, Schematic } from "@synnaxlabs/pluto";
import {
  bounds,
  box,
  deep,
  dimensions,
  type direction,
  location,
  xy,
} from "@synnaxlabs/x";
import {
  type PointerEvent,
  type ReactElement,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { type TabProps, useChange, useSpecOf } from "@/feature/schematic/toolbar/tab";
import { CSS } from "@/platform/css";
import { MultiEdit } from "@/platform/multiedit";

type Labeled = Schematic.Node.LabeledNodeConfig;
type Items = Schematic.Node.Places.Placeable[];
type Side = Schematic.Node.Places.Side;
type Sides = Schematic.Node.Places.Sides;
type Spot = Schematic.Node.Places.Spot;

const isLabeled = (config: Schematic.ElementConfig): config is Labeled =>
  Schematic.Node.isConfig(config) && Schematic.Node.isLabeled(config);

// The picture has a fixed size and its own scale, in pixels.
const PICTURE: dimensions.Dimensions = { width: 240, height: 114 };
const SPACING: Schematic.Node.Places.Spacing = { offset: 6, gap: 4 };
const MAX_BODY = 44;
const MIN_BODY = 18;
const NUDGE_BOUNDS: bounds.Bounds = { lower: -24, upper: 24 };

const NAMES: Record<string, string> = {
  label: "Name",
  readout: "Readout",
  control: "Control",
};
const SIZES: ReadonlyMap<string, dimensions.Dimensions> = new Map([
  ["label", { width: 42, height: 17 }],
  ["readout", { width: 54, height: 17 }],
  ["control", { width: 50, height: 17 }],
]);

const clampNudge = ({ x, y }: xy.XY): xy.XY => ({
  x: bounds.clamp(NUDGE_BOUNDS, x),
  y: bounds.clamp(NUDGE_BOUNDS, y),
});

const locatePlaced = (sides: Sides, body: box.Box): Map<string, box.Box> => {
  const located = new Map<string, box.Box>();
  Object.values(sides).forEach((side) => {
    const boxes = Schematic.Node.Places.locate(side, { box: body }, SIZES, SPACING);
    side.items.forEach(({ item: { itemKey }, nudge }) => {
      const at = boxes.get(itemKey);
      if (at != null) located.set(itemKey, box.translate(at, clampNudge(nudge)));
    });
  });
  return located;
};

// An item that nobody placed is on no side. It draws beside the readout, or under the
// body, as the schematic does when nothing is in the way.
const locateAll = (items: Items, sides: Sides, body: box.Box): Map<string, box.Box> => {
  const next = locatePlaced(sides, body);
  items.forEach(({ itemKey, floating }) => {
    const size = SIZES.get(itemKey);
    if (floating !== true || size == null || next.has(itemKey)) return;
    const readout = next.get("readout");
    const by = readout ?? body;
    const center = box.center(by);
    let left = center.x - size.width / 2;
    let top = box.bottom(by) + SPACING.offset;
    if (readout != null) {
      top = center.y - size.height / 2;
      left =
        box.right(readout) <= box.left(body)
          ? box.left(readout) - SPACING.gap - size.width
          : box.right(readout) + SPACING.gap;
    }
    next.set(itemKey, box.construct({ x: left, y: top }, size));
  });
  return next;
};

const fitOf = ({ width, height }: dimensions.Dimensions): number =>
  width === 0 || height === 0 ? 0 : Math.min(MAX_BODY / width, MAX_BODY / height);

// Room for one more item on each side, so a place that a drag can take is not cut off.
const ROOM: dimensions.Dimensions = { width: 60, height: 23 };

// The body and its items sit in the middle of the picture together.
const placeBody = (
  items: Items,
  sides: Sides,
  drawing: dimensions.Dimensions,
): box.Box => {
  const fit = fitOf(drawing);
  const size = {
    width: Math.max(MIN_BODY, drawing.width * fit),
    height: Math.max(MIN_BODY, drawing.height * fit),
  };
  const body = box.construct(xy.ZERO, size);
  const reach = box.construct(
    { x: -ROOM.width, y: -ROOM.height },
    { width: size.width + 2 * ROOM.width, height: size.height + 2 * ROOM.height },
  );
  const all = [reach, ...locateAll(items, sides, body).values()];
  const left = Math.min(...all.map((b) => box.left(b)));
  const right = Math.max(...all.map((b) => box.right(b)));
  const top = Math.min(...all.map((b) => box.top(b)));
  const bottom = Math.max(...all.map((b) => box.bottom(b)));
  return box.construct(
    { x: (PICTURE.width - left - right) / 2, y: (PICTURE.height - top - bottom) / 2 },
    size,
  );
};

const styleOf = (
  b: box.Box,
): dimensions.Dimensions & { left: number; top: number } => ({
  left: box.left(b),
  top: box.top(b),
  width: box.width(b),
  height: box.height(b),
});

interface DrawingProps {
  config: Labeled;
  /** fit is the scale that the picture shows the symbol at. */
  fit: number;
  onResize: (size: dimensions.Dimensions) => void;
}

// Reports the size that the symbol draws at, so the picture can scale it.
const Drawing = ({ config, fit, onResize }: DrawingProps): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  const { Preview } = Schematic.Node.resolveSpec(config.variant);
  useLayoutEffect(() => {
    const el = ref.current;
    if (el == null) return;
    const read = (): void =>
      onResize({ width: el.offsetWidth, height: el.offsetHeight });
    read();
    const observer = new ResizeObserver(read);
    observer.observe(el);
    return () => observer.disconnect();
  }, [onResize]);
  return (
    <div
      ref={ref}
      className={CSS.BE("schematic-places", "drawing")}
      style={{ scale: fit }}
    >
      <Preview {...config} />
    </div>
  );
};

interface Drag {
  itemKey: string;
  offset: xy.XY;
}

interface PictureProps {
  config: Labeled;
  items: Items;
  sides: Sides;
  /** sidesWith returns the sides with an item that nobody placed on one of them. */
  sidesWith: (itemKey: string) => Sides;
  picked: string;
  onPick: (itemKey: string) => void;
  onDrop: (itemKey: string, to: Side) => void;
}

const Picture = ({
  config,
  items,
  sides,
  sidesWith,
  picked,
  onPick,
  onDrop,
}: PictureProps): ReactElement => {
  const [size, setSize] = useState(dimensions.ZERO);
  const [drag, setDrag] = useState<Drag | null>(null);
  const pressed = useRef("");
  const escape = useRef<AbortController | null>(null);
  useEffect(() => () => escape.current?.abort(), []);

  const body = placeBody(items, sides, size);
  const boxes = locateAll(items, sides, body);
  const landingOf = ({ itemKey, offset }: Drag): { all: Spot[]; target?: Spot } => {
    const from = boxes.get(itemKey);
    if (from == null) return { all: [] };
    const { holds } = Schematic.Node.insideOf(config);
    const all = Schematic.Node.Places.spots(
      sidesWith(itemKey),
      itemKey,
      { box: body },
      SIZES,
      SPACING,
      holds,
    );
    const target = Schematic.Node.Places.nearest(all, box.translate(from, offset));
    return { all, target };
  };
  const landing = drag == null ? null : landingOf(drag);

  const startDrag = Cursor.useDrag({
    onStart: () => {
      const listeners = new AbortController();
      escape.current = listeners;
      // Escape ends the drag only, and the selection stays.
      const handleKey = (e: KeyboardEvent): void => {
        if (e.key !== "Escape") return;
        e.stopPropagation();
        e.preventDefault();
        listeners.abort();
        setDrag(null);
      };
      const options = { capture: true, signal: listeners.signal };
      window.addEventListener("keydown", handleKey, options);
      setDrag({ itemKey: pressed.current, offset: xy.ZERO });
    },
    onMove: (pointer) => {
      if (escape.current?.signal.aborted === false) {
        const offset = xy.construct(box.signedDims(pointer));
        setDrag({ itemKey: pressed.current, offset });
      }
    },
    onEnd: (pointer, e) => {
      const cancelled = escape.current?.signal.aborted !== false;
      escape.current?.abort();
      setDrag(null);
      if (cancelled || e.type === "pointercancel") return;
      const offset = xy.construct(box.signedDims(pointer));
      const itemKey = pressed.current;
      const { target } = landingOf({ itemKey, offset });
      if (target != null) onDrop(itemKey, target.side);
    },
  });
  const handlePointerDown = (e: PointerEvent, itemKey: string): void => {
    pressed.current = itemKey;
    onPick(itemKey);
    startDrag(e);
  };

  return (
    <div className={CSS.B("schematic-places")} style={PICTURE}>
      <div className={CSS.BE("schematic-places", "body")} style={styleOf(body)} inert>
        <Drawing config={config} fit={fitOf(size)} onResize={setSize} />
      </div>
      {landing != null && (
        <svg className={CSS.BE("schematic-places", "hints")} aria-hidden>
          {landing.all.map((spot, i) => {
            const { x, y } = box.center(spot.box);
            return spot === landing.target ? null : (
              <circle key={i} cx={x} cy={y} r={2} />
            );
          })}
          {landing.target != null && (
            <rect
              x={box.left(landing.target.box)}
              y={box.top(landing.target.box)}
              width={box.width(landing.target.box)}
              height={box.height(landing.target.box)}
              rx={3}
            />
          )}
        </svg>
      )}
      {[...boxes].map(([itemKey, at]) => {
        const held = drag?.itemKey === itemKey;
        return (
          <button
            key={itemKey}
            type="button"
            aria-pressed={picked === itemKey}
            className={CSS.cls(
              CSS.BE("schematic-places", "item"),
              Cursor.DRAG_CLASS,
              held && CSS.M("held"),
            )}
            style={styleOf(held ? box.translate(at, drag.offset) : at)}
            onPointerDown={(e) => handlePointerDown(e, itemKey)}
            onClick={() => onPick(itemKey)}
          >
            {NAMES[itemKey]}
          </button>
        );
      })}
    </div>
  );
};

const ALIGNS = {
  x: [
    ["start", "Left", <Icon.Align.Left key="start" />],
    ["center", "Center", <Icon.Align.XCenter key="center" />],
    ["end", "Right", <Icon.Align.Right key="end" />],
  ],
  y: [
    ["start", "Top", <Icon.Align.Top key="start" />],
    ["center", "Center", <Icon.Align.YCenter key="center" />],
    ["end", "Bottom", <Icon.Align.Bottom key="end" />],
  ],
} as const;

/**
 * PlacesSection places the items around the selected symbols. The symbol with the most
 * items stands for the rest in the picture, and a change goes to every symbol. It shows
 * nothing when no symbol draws an item.
 */
export const PlacesSection = ({ configs, total }: TabProps): ReactElement | null => {
  const change = useChange();
  const os = OS.use();
  const [chosen, setChosen] = useState("label");
  const labeled = [...configs].flatMap(([key, base]) =>
    isLabeled(base) ? [{ key, base }] : [],
  );
  const specOf = useSpecOf(labeled.map(({ base }) => base));
  const nodes = Schematic.useNodes({ keys: labeled.map(({ key }) => key) });
  const names = new Map(nodes.map(({ key, name }) => [key, name]));
  const deleted = Channel.useDeletedKeys(
    labeled.flatMap(({ base }) => [
      ...Schematic.Node.channelsOf(base),
      ...Schematic.Node.commandChannelsOf(base),
    ]),
  );
  const symbols = labeled
    .map(({ key, base }) => {
      const name = names.get(key) ?? "";
      const items = Schematic.Node.itemsOf(base, { specOf, name, deleted });
      return { key, base, items };
    })
    .filter(({ items }) => items.length > 0);
  if (symbols.length === 0) return null;

  // An item that nobody placed is on a side only while a person places it.
  const sidesOf = (
    { base, items }: (typeof symbols)[number],
    placing?: string,
  ): Sides =>
    Schematic.Node.Places.arrange(
      items.map((i) => (i.itemKey === placing ? { ...i, floating: false } : i)),
      base.places,
      Schematic.Node.Places.frameOf(base),
      Schematic.Node.insideOf(base).holds,
    );
  const update = (next: (symbol: (typeof symbols)[number]) => Labeled): void => {
    const updates: schematic.SetChangedArgs[] = [];
    symbols.forEach((symbol) => {
      const { key, base } = symbol;
      const changed = next(symbol);
      if (!deep.equal(changed, base)) updates.push({ key, base, next: changed });
    });
    change(updates);
  };
  const withSide = (base: Labeled, side: Side): Labeled => ({
    ...base,
    places: Schematic.Node.Places.write(
      base.places,
      Schematic.Node.Places.frameOf(base),
      [side],
    ),
  });

  const shown = symbols.reduce((a, b) => (b.items.length > a.items.length ? b : a));
  const sides = sidesOf(shown);
  const picked = shown.items.some(({ itemKey }) => itemKey === chosen)
    ? chosen
    : shown.items[0].itemKey;
  const sideWith = (all: Sides): Side | undefined =>
    Object.values(all).find(({ items }) =>
      items.some(({ item }) => item.itemKey === picked),
    );
  const side = sideWith(sides);

  // Only the dragged item moves, so every other item of a symbol keeps its side. A
  // symbol that already has the item there stores nothing.
  const handleDrop = (itemKey: string, to: Side): void =>
    update((symbol) => {
      const { base } = symbol;
      if (to.side === "center" && !Schematic.Node.insideOf(base).holds) return base;
      const { drop, frameOf, layoutKey } = Schematic.Node.Places;
      const places = drop(
        base.places,
        frameOf(base),
        sidesOf(symbol, itemKey),
        itemKey,
        to,
      );
      const next = { ...base, places };
      const after = sidesOf({ ...symbol, base: next });
      return layoutKey(after) === layoutKey(sidesOf(symbol)) ? base : next;
    });
  // Each symbol keeps its items on their sides. Only the side of the picked item
  // changes.
  const handleSide = (patch: Partial<Pick<Side, "direction" | "align">>): void =>
    update((symbol) => {
      const own = sideWith(sidesOf(symbol));
      if (own == null || own.side === "center") return symbol.base;
      return withSide(symbol.base, { ...own, ...patch });
    });
  const handleReset = (): void =>
    update(({ base }) => ({
      ...base,
      places: { items: [], sides: [] },
      label: { ...base.label, direction: "x" },
    }));

  return (
    <Form.Section
      title="Places"
      actions={
        <>
          <MultiEdit.Reach count={symbols.length} total={total} />
          <Button.Button variant="text" size="small" onClick={handleReset}>
            <Icon.Reset />
            Reset
          </Button.Button>
        </>
      }
    >
      <Form.Column>
        <Picture
          config={shown.base}
          items={shown.items}
          sides={sides}
          sidesWith={(itemKey) => sidesOf(shown, itemKey)}
          picked={picked}
          onPick={setChosen}
          onDrop={handleDrop}
        />
      </Form.Column>
      <Form.Column>
        {side != null && side.side !== "center" && (
          <>
            <Input.Item label="Arrange" padHelpText={false}>
              <Select.Buttons
                value={side.direction}
                onChange={(direction: direction.Direction) => handleSide({ direction })}
                disabled={side.items.length < 2}
              >
                <Select.Item itemKey="y">Stacked</Select.Item>
                <Select.Item itemKey="x">Side by side</Select.Item>
              </Select.Buttons>
            </Input.Item>
            <Input.Item label="Align" padHelpText={false}>
              <Select.Buttons
                value={side.align}
                onChange={(align: schematic.SideAlign) => handleSide({ align })}
              >
                {ALIGNS[location.direction(side.side) === "y" ? "x" : "y"].map(
                  ([align, name, icon]) => (
                    <Select.Item
                      key={align}
                      itemKey={align}
                      tooltip={name}
                      aria-label={name}
                    >
                      {icon}
                    </Select.Item>
                  ),
                )}
              </Select.Buttons>
            </Input.Item>
          </>
        )}
        <Text.Text
          level="small"
          color={9}
          className={CSS.BE("schematic-places", "hint")}
        >
          On the schematic, hold {os === "macOS" ? "⌘" : "Ctrl"} in a drag to place an
          item off its side.
        </Text.Text>
      </Form.Column>
    </Form.Section>
  );
};
