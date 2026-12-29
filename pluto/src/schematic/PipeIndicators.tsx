// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/PipeIndicators.css";

import type { schematic } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { map, xy } from "@synnaxlabs/x";
import { EdgeLabelRenderer } from "@xyflow/react";
import { memo, type ReactElement, useSyncExternalStore } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { Edge } from "@/schematic/edge";
import { Lens } from "@/schematic/lens";
import { Node } from "@/schematic/node";
import { useAllEdges } from "@/schematic/queries";
import { Problem } from "@/vis/problem";

// A pipe with no straight stretch this long is a stub. The indicator of a symbol at its
// end speaks for it.
const STUB = 60;

type Reports = ReturnType<typeof Problem.useReports>;

interface Stretch {
  length: number;
  center: xy.XY;
}

/** @returns the longest straight stretch of the lines, the first of two equal ones. */
const longestStretch = (lines: Edge.Lines.Line[]): Stretch => {
  let longest: Stretch = { length: 0, center: xy.ZERO };
  for (const { points } of lines)
    for (let i = 1; i < points.length; i++) {
      const [from, to] = [points[i - 1], points[i]];
      const length = xy.distance(from, to);
      // Rounding never moves the indicator from one equal stretch to another.
      if (length > longest.length + 0.5)
        longest = { length, center: xy.lerp(from, to, 0.5) };
    }
  return longest;
};

interface PipeIndicatorProps extends xy.XY {
  /** The key that the lines of the pipe share. */
  pipe: string;
  /** The lines of the pipe that lost data. */
  edges: schematic.Edge[];
  reports: Reports;
  explained: boolean;
}

// A drag moves lines each frame, and only the indicators that move draw again.
const PipeIndicator = memo(
  ({ pipe, edges, reports, x, y, explained }: PipeIndicatorProps): ReactElement => {
    const keys = edges.map(({ key }) => key);
    const faded = Lens.useFadedKeys(keys);
    const reasons = Problem.useCauses().flatMap((cause) => {
      const line = cause.parts.find(({ group }) => group === pipe);
      if (line == null) return [];
      return <Problem.Reason key={cause.key} cause={cause} part={line.key} />;
    });
    const lost = keys.flatMap((key) => reports.get(key) ?? []);
    const badges = lost.map(Node.Indicator.badgesOf);
    return (
      <Tooltip.Dialog hide={!explained || reasons.length === 0}>
        <Flex.Box y>{reasons}</Flex.Box>
        <div
          className={CSS.cls(
            CSS.B("pipe-indicator"),
            keys.every((key) => faded.has(key)) && CSS.BM("pipe-indicator", "faded"),
          )}
          style={{ left: x, top: y }}
        >
          {lost.some(({ deleted }) => deleted) ? (
            <Badge.Badge>{Channel.DELETED_TEXT}</Badge.Badge>
          ) : (
            <Node.Indicator.Badges
              stale={badges.some(({ stale }) => stale)}
              unknown={badges.some(({ unknown }) => unknown)}
            />
          )}
        </div>
      </Tooltip.Dialog>
    );
  },
);
PipeIndicator.displayName = "PipeIndicator";

interface PlacedProps extends PipeIndicatorsProps {
  pipes: ReadonlyMap<string, schematic.Edge[]>;
  reports: Reports;
}

const Placed = ({ pipes, reports, explained }: PlacedProps): ReactElement => {
  const store = Edge.Lines.useStore("Schematic.PipeIndicators");
  const lines = useSyncExternalStore(store.subscribe, store.get);
  const byKey = new Map(lines.map((line) => [line.key, line]));
  // A symbol with no channel reports too, but its indicator speaks for no lost data.
  const isLost = (key: string): boolean => {
    const report = reports.get(key);
    return report != null && (report.deleted || Problem.isShown(report));
  };
  return (
    <EdgeLabelRenderer>
      {[...pipes].map(([pipe, edges]) => {
        const { length, center } = longestStretch(
          edges.flatMap((edge) => byKey.get(edge.key) ?? []),
        );
        const isBesideLost = edges.some(
          ({ source, target }) => isLost(source.node) || isLost(target.node),
        );
        if (length === 0 || (length < STUB && isBesideLost)) return null;
        return (
          <PipeIndicator
            key={pipe}
            pipe={pipe}
            edges={edges}
            reports={reports}
            {...center}
            explained={explained}
          />
        );
      })}
    </EdgeLabelRenderer>
  );
};

export interface PipeIndicatorsProps {
  /** Whether a pointer on an indicator shows why the data is lost. */
  explained: boolean;
}

/**
 * PipeIndicators shows which pipes lost data. A pipe has one indicator however many
 * lines and tees make it, in the middle of the longest straight stretch that lost data,
 * away from the tees and the symbols. Render it inside the diagram.
 */
export const PipeIndicators = ({
  explained,
}: PipeIndicatorsProps): ReactElement | null => {
  const reports = Problem.useReports();
  const edges = useAllEdges();
  const pipes = new Map<string, schematic.Edge[]>();
  for (const edge of edges) {
    const pipe = reports.get(edge.key)?.group;
    if (pipe != null) map.getOrInsert(pipes, pipe, () => []).push(edge);
  }
  if (pipes.size === 0) return null;
  return <Placed pipes={pipes} reports={reports} explained={explained} />;
};
