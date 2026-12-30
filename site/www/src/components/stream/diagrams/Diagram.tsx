// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useId, useMemo } from "react";

import type { CalcDiagramState } from "@/components/stream/calcTimeline";
import { Node, PillNode } from "@/components/stream/diagrams/Node";
import { stack } from "@/components/stream/diagrams/stack";
import {
  MINI_TAB_EXTEND,
  MiniTab,
  Tab,
  TAB_EXTEND,
} from "@/components/stream/diagrams/Tab";
import {
  BLUE_TAB_COLORS,
  deriveNodeState,
  resolveNodeColors,
} from "@/components/stream/diagrams/theme";
import { Trace } from "@/components/stream/diagrams/Trace";
import type { DiagramDef, Direction } from "@/components/stream/diagrams/types";

const DOT_SIZE = 0.5;
const DOT_SPACING = 16;
const DOT_COLOR = "var(--pluto-gray-l5)";
const SURFACE_BG = "var(--pluto-gray-l2-30)";

const WRAPPER_STYLE: React.CSSProperties = {
  position: "relative",
  display: "flex",
  alignItems: "center",
  justifyContent: "center",
  width: "100%",
  height: "100%",
  overflow: "hidden",
  backgroundColor: SURFACE_BG,
  backgroundImage: `radial-gradient(circle, ${DOT_COLOR} ${DOT_SIZE}px, transparent ${DOT_SIZE}px)`,
  backgroundSize: `${DOT_SPACING}px ${DOT_SPACING}px`,
};

interface DiagramProps {
  def: DiagramDef;
  state: CalcDiagramState;
}

interface SvgProps extends DiagramProps {
  direction: Direction;
}

const Svg = ({ def, state, direction }: SvgProps): ReactElement => {
  const uid = useId();
  const nodeMap = new Map(def.nodes.map((n) => [n.id, n]));
  const isPill = def.variant === "pill";
  const down = direction === "down";
  const [, , width, height] = def.viewBox.split(" ").map(Number);

  const hasEndTab = new Set(def.edges.map((e) => e.from));
  const hasStartTab = new Set(def.edges.map((e) => e.to));

  const NodeComp = isPill ? PillNode : Node;

  const pillGlowId = `${uid}-pill-glow`;

  return (
    <svg
      viewBox={def.viewBox}
      width={width}
      height={height}
      className={`flow-diagram__svg flow-diagram__svg--${down ? "narrow" : "wide"}`}
    >
      {isPill && (
        <defs>
          <filter id={pillGlowId} x="-50%" y="-50%" width="200%" height="200%">
            <feDropShadow
              dx={0}
              dy={0}
              stdDeviation={8}
              floodColor="var(--pluto-primary-p1)"
              floodOpacity={0.4}
            />
          </filter>
        </defs>
      )}
      {/* Traces */}
      {def.edges.map((edge, i) => {
        const from = nodeMap.get(edge.from)!;
        const to = nodeMap.get(edge.to)!;
        const fromActive = state.activeNodes.includes(edge.from);
        const toActive = state.activeNodes.includes(edge.to);
        const flowing = fromActive || toActive;
        const excluded = state.excludedNodes.includes(edge.from);
        const pad = isPill ? MINI_TAB_EXTEND : TAB_EXTEND;
        const start = down
          ? { x1: from.x, y1: from.y + from.h / 2 + pad }
          : { x1: from.x + from.w / 2 + pad, y1: from.y };
        const end = down
          ? { x2: to.x, y2: to.y - to.h / 2 - pad }
          : { x2: to.x - to.w / 2 - pad, y2: to.y };
        return (
          <Trace
            key={`${edge.from}-${edge.to}`}
            pathId={`${uid}-t-${i}`}
            {...start}
            {...end}
            direction={direction}
            flowing={flowing}
            excluded={excluded}
          />
        );
      })}

      {/* Tabs (behind nodes) */}
      {def.nodes.map((node) => {
        const nodeState = deriveNodeState(
          node.id,
          state.activeNodes,
          state.excludedNodes,
          state.alarmNodes,
        );
        const colors = resolveNodeColors(nodeState);
        const dx = down ? 0 : node.w / 2;
        const dy = down ? node.h / 2 : 0;
        const TabComp = isPill ? MiniTab : Tab;
        const tabColors = isPill ? { ...colors, ...BLUE_TAB_COLORS } : colors;
        return (
          <g key={`tabs-${node.id}`}>
            {hasEndTab.has(node.id) && (
              <TabComp
                x={node.x + dx}
                y={node.y + dy}
                side="end"
                direction={direction}
                colors={tabColors}
              />
            )}
            {hasStartTab.has(node.id) && (
              <TabComp
                x={node.x - dx}
                y={node.y - dy}
                side="start"
                direction={direction}
                colors={tabColors}
              />
            )}
          </g>
        );
      })}

      {/* Node bodies (on top) */}
      {def.nodes.map((node) => {
        const nodeState = deriveNodeState(
          node.id,
          state.activeNodes,
          state.excludedNodes,
          state.alarmNodes,
        );
        const colors = resolveNodeColors(nodeState);
        return (
          <NodeComp
            key={node.id}
            x={node.x}
            y={node.y}
            w={node.w}
            h={node.h}
            label={node.label}
            icon={node.icon}
            value={state.nodeValues[node.id]}
            colors={colors}
            state={nodeState}
            direction={direction}
            filterId={isPill ? pillGlowId : undefined}
          />
        );
      })}
    </svg>
  );
};

/**
 * Draws the nodes of a calculation and the data that flows between them. A narrow
 * column gets a second layout that runs from top to bottom, so its text keeps a
 * readable size.
 */
export const Diagram = ({ def, state }: DiagramProps): ReactElement => {
  const narrow = useMemo(() => stack(def), [def]);
  return (
    <div className="flow-diagram" style={WRAPPER_STYLE}>
      <Svg def={def} state={state} direction="right" />
      <Svg def={narrow} state={state} direction="down" />
    </div>
  );
};
