// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/spacing/SpacingBars.css";

import { schematic } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Input } from "@synnaxlabs/lyra/input";
import { array, box, type direction, xy } from "@synnaxlabs/x";
import {
  type NodesStore,
  useEqualSelector,
  useNodesStore,
  useViewportStore,
} from "@xyflow/react";
import {
  type KeyboardEvent,
  type MouseEvent,
  type ReactElement,
  useRef,
  useState,
} from "react";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import {
  useElementConfig,
  useElementName,
  usePinned,
  useReadConfig,
  useSingleDispatch,
  useWholeGroup,
} from "@/schematic/queries";
import {
  type Band,
  bandOf,
  clearOf,
  dragGap,
  dragPadding,
  type Keys,
  scopeOf,
  type Side,
  SIDES,
  withSides,
} from "@/schematic/spacing/spacing";
import { Diagram } from "@/vis/diagram";

const { isConfig, isLaidOut, paddingOf, SPACING_BOUNDS, useFrame } = Node.GroupBox;

/** LENGTH and WIDTH are the sides of the box that takes the presses of a bar, in
 * pixels of the screen. */
const LENGTH = 36;
const WIDTH = 12;

/** PORT is how much of a connection point a bar leaves free around its middle. */
const PORT = 5;

interface BarProps {
  band: Band;
  label: string;
  value: number;
  /** lit shows the band, and active also the value. */
  lit: boolean;
  active: boolean;
  /** pad is true for a bar that shows only while the pointer is over the group. */
  pad?: boolean;
  onHover: (hovered: boolean) => void;
  onStart: (keys: Keys) => void;
  /** onMove takes the distance from the start of the drag, in pixels of the diagram. */
  onMove: (by: number, keys: Keys) => void;
  onEnd: () => void;
  onCancel: () => void;
  /** onOpen takes a click, which opens the field. */
  onOpen: (keys: Keys) => void;
  onType: (value: number) => void;
  onClose: () => void;
}

const Bar = ({
  band: { axis, box: b, mid },
  label,
  value,
  lit,
  active,
  pad = false,
  onHover,
  onStart,
  onMove,
  onEnd,
  onCancel,
  onOpen,
  onType,
  onClose,
}: BarProps): ReactElement => {
  const [dx, dy, zoom] = useViewportStore((s) => s.transform);
  const [typing, setTyping] = useState(false);
  const draggedRef = useRef(false);
  const handlePointerDown = Cursor.useDrag({
    preventDefault: true,
    onStart: (_, __, e) => {
      draggedRef.current = true;
      onStart(e);
    },
    onMove: (b, e) =>
      onMove((axis === "x" ? box.signedWidth(b) : box.signedHeight(b)) / zoom, e),
    onEnd,
    onCancel,
  });
  // The click that ends a drag opens no field.
  const handleClick = (e: MouseEvent): void => {
    const dragged = draggedRef.current;
    draggedRef.current = false;
    if (dragged) return;
    setTyping(true);
    onOpen(e);
  };
  const close = (): void => {
    setTyping(false);
    onClose();
  };
  const handleKeyDown = (e: KeyboardEvent): void => {
    e.stopPropagation();
    if (e.key === "Enter" || e.key === "Escape") close();
  };
  const along = zoom * mid;
  return (
    <div
      className={CSS.cls(
        CSS.B("spacing-bar"),
        CSS.dir(axis),
        pad && CSS.BM("spacing-bar", "pad"),
        lit && CSS.BM("spacing-bar", "lit"),
        active && CSS.BM("spacing-bar", "active"),
      )}
      style={{
        left: dx + zoom * box.left(b),
        top: dy + zoom * box.top(b),
        width: zoom * box.width(b),
        height: zoom * box.height(b),
      }}
    >
      <div
        className={CSS.cls(
          CSS.BE("spacing-bar", "hit"),
          Cursor.DRAG_CLASS,
          "nodrag",
          "nopan",
        )}
        style={
          axis === "x"
            ? { top: along, width: WIDTH, height: LENGTH }
            : { left: along, width: LENGTH, height: WIDTH }
        }
        aria-label={`${label} ${value} px`}
        onPointerDown={handlePointerDown}
        onPointerEnter={() => onHover(true)}
        onPointerLeave={() => onHover(false)}
        onClick={handleClick}
      />
      {(typing || active) && (
        <div
          className={CSS.cls(CSS.BE("spacing-bar", "value"), "nodrag", "nopan")}
          style={axis === "x" ? { top: along } : { left: along }}
        >
          {typing ? (
            <div
              role="presentation"
              className={CSS.BE("spacing-bar", "field")}
              onKeyDown={handleKeyDown}
            >
              <Input.Numeric
                size="small"
                value={value}
                onChange={onType}
                onBlur={close}
                bounds={SPACING_BOUNDS}
                integer
                showDragHandle={false}
                endContent="px"
                aria-label={label}
                autoFocus
              />
            </div>
          ) : (
            <span className={CSS.BE("spacing-bar", "tag")}>{value}</span>
          )}
        </div>
      )}
    </div>
  );
};

/** Target is the one group that a person selects. */
interface Target {
  nodeKey: string;
  config: Node.GroupBox.Config;
  frame: Node.GroupBox.Frame;
  /** clear moves the bar of a band off the points that pipes connect to. */
  clear: (band: Band) => Band;
}

/** Write changes the config of a group, unless it stays as it was. */
interface Write {
  (change: (c: Node.GroupBox.Config) => Node.GroupBox.Config): void;
}

const useWrite = (nodeKey: string): Write => {
  const readConfig = useReadConfig();
  const dispatch = useSingleDispatch();
  return (change) => {
    const base = readConfig(nodeKey);
    if (!isConfig(base)) return;
    const actions = schematic.setChanged({ key: nodeKey, base, next: change(base) });
    if (actions.length > 0) dispatch(actions);
  };
};

const GAP_LABEL: Record<direction.Direction, string> = {
  x: "Gap between columns",
  y: "Gap between lines",
};

const Gaps = ({ nodeKey, config, frame, clear }: Target): ReactElement | null => {
  const write = useWrite(nodeKey);
  const [hovered, setHovered] = useState<string | null>(null);
  const [active, setActive] = useState<string | null>(null);
  const startRef = useRef(0);
  if (!isLaidOut(config)) return null;
  const { gap: value } = config.layout;
  const setGap = (gap: number): void =>
    write((c) => (isLaidOut(c) ? { ...c, layout: { ...c.layout, gap } } : c));
  const stop = (): void => setActive(null);
  return (
    <>
      {frame.gaps.map(({ axis, index, box, mid }) => {
        const key = `${axis}${index}`;
        return (
          <Bar
            key={key}
            band={clear({ axis, box, mid })}
            label={GAP_LABEL[axis]}
            value={value}
            // One setting drives all gaps, so they light up together.
            lit={hovered != null || active != null}
            active={active === key || (active == null && hovered === key)}
            onHover={(on) => setHovered(on ? key : null)}
            onStart={() => {
              startRef.current = value;
              setActive(key);
            }}
            onMove={(by, keys) => setGap(dragGap(startRef.current, index, by, keys))}
            onEnd={stop}
            onCancel={() => {
              setGap(startRef.current);
              stop();
            }}
            onOpen={() => setActive(key)}
            onType={setGap}
            onClose={stop}
          />
        );
      })}
    </>
  );
};

const NO_SIDES: readonly Side[] = [];

const PAD_LABELS: Record<Side, string> = {
  top: "Top padding",
  right: "Right padding",
  bottom: "Bottom padding",
  left: "Left padding",
};

const Pads = ({ nodeKey, config, frame, clear }: Target): ReactElement => {
  const write = useWrite(nodeKey);
  const padding = paddingOf(config);
  const [hovered, setHovered] = useState<Side | null>(null);
  // The sides that a drag or the open field sets.
  const [active, setActive] = useState(NO_SIDES);
  const startRef = useRef(config.padding);
  const setPadding = (next?: schematic.Padding): void =>
    write(({ padding: _, ...rest }) =>
      next == null ? rest : { ...rest, padding: next },
    );
  const activate = (sides: readonly Side[]): void =>
    setActive((prev) => (array.equalUnordered(prev, sides) ? prev : sides));
  const stop = (): void => setActive(NO_SIDES);
  return (
    <>
      {SIDES.map((side) => {
        const on = active.includes(side) || (active.length === 0 && hovered === side);
        return (
          <Bar
            key={side}
            band={clear(bandOf(side, frame, padding))}
            label={PAD_LABELS[side]}
            value={padding[side]}
            lit={on}
            active={on}
            pad
            onHover={(over) => setHovered(over ? side : null)}
            onStart={(keys) => {
              startRef.current = config.padding;
              activate(scopeOf(side, keys));
            }}
            onMove={(by, keys) => {
              activate(scopeOf(side, keys));
              const start = paddingOf({ ...config, padding: startRef.current });
              setPadding(dragPadding(start, side, by, keys));
            }}
            onEnd={stop}
            onCancel={() => {
              setPadding(startRef.current);
              stop();
            }}
            onOpen={(keys) => activate(scopeOf(side, keys))}
            onType={(value) => setPadding(withSides(padding, active, value))}
            onClose={stop}
          />
        );
      })}
    </>
  );
};

/** usePorts returns the points that the pipes of the nodes connect to. */
const usePorts = (keys: readonly string[]): xy.XY[] =>
  useNodesStore(
    useEqualSelector(
      (s: NodesStore) =>
        keys.flatMap((key) => {
          const node = s.nodeLookup.get(key);
          if (node == null) return [];
          return Diagram.portsOf(node.internals).map((p) => p.position);
        }),
      (a, b) => a.length === b.length && a.every((p, i) => xy.equals(p, b[i])),
    ),
  );

interface BarsProps {
  nodeKey: string;
  config: Node.GroupBox.Config;
  /** selected holds the group and its parts. */
  selected: readonly string[];
}

const Bars = ({ nodeKey, config, selected }: BarsProps): ReactElement | null => {
  const name = useElementName({ elKey: nodeKey });
  const frame = useFrame({ nodeKey, config, name });
  const ports = usePorts(selected);
  const zoom = useViewportStore((s) => s.transform[2]);
  const held = Node.GroupBox.Held.useMembers();
  // The bars would trail behind a group that moves.
  if (frame == null || frame.measuring || held.length > 0) return null;
  const reach = { along: (LENGTH / 2 + PORT) / zoom, across: WIDTH / 2 / zoom };
  const target: Target = {
    nodeKey,
    config,
    frame,
    clear: (band) => clearOf(band, ports, reach),
  };
  return (
    <div className={CSS.B("spacing-bars")}>
      <Gaps {...target} />
      <Pads {...target} />
    </div>
  );
};

export interface SpacingBarsProps {
  selected: string[];
}

/**
 * SpacingBars draws the bars that set the gap and the padding of the one group that is
 * selected as a whole. A drag of a bar sets its value, and a click opens a field to
 * type it. Render it inside the diagram, in edit mode.
 */
export const SpacingBars = ({ selected }: SpacingBarsProps): ReactElement | null => {
  const nodeKey = useWholeGroup({ keys: selected });
  const config = useElementConfig({ elKey: nodeKey ?? "" });
  const pinned = usePinned();
  if (nodeKey == null || pinned.has(nodeKey) || !isConfig(config)) return null;
  if (Node.GroupBox.isContainer(config) || Node.GroupBox.isAssembly(config))
    return null;
  return <Bars key={nodeKey} nodeKey={nodeKey} config={config} selected={selected} />;
};
