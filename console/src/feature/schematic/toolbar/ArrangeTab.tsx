// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { actions, schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { Diagram, Schematic } from "@synnaxlabs/pluto";
import type { direction } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef, useState } from "react";

import {
  type Arrangeable,
  type Gaps,
  useArrange,
  useOperations,
} from "@/feature/schematic/arrange";
import { LineRouteSection, linesOf } from "@/feature/schematic/toolbar/LineSections";
import { Reach, type TabProps, useChange } from "@/feature/schematic/toolbar/tab";

// An eighth of the default drag speed of a numeric field.
const GAP_DRAG_SCALE = { x: 1.25, y: 0.125 };

const GAPS: Array<{ dir: direction.Direction; label: string; space: string }> = [
  { dir: "x", label: "Gap across", space: "Space evenly across" },
  { dir: "y", label: "Gap down", space: "Space evenly down" },
];

const ALT: Triggers.Trigger[] = [["Alt"]];

const NO_GAPS: Gaps = { x: null, y: null };

interface Drag {
  dir: direction.Direction;
  /** The value that the drag handle scrubs from. */
  from: number;
  spread: (change: number) => number;
  /** tx gathers the moves of the drag into one undo step, however long it pauses. */
  tx: actions.Transaction<schematic.Action>;
}

/** @returns whether the Arrange tab has a field for the selection. */
export const hasArrange = (
  configs: Map<string, Schematic.ElementConfig>,
  { alignable, rotatable }: Arrangeable,
): boolean => alignable || rotatable || linesOf(configs).size > 0;

export interface ArrangeTabProps extends TabProps, Arrangeable {
  /** The keys of the selection. */
  keys: string[];
}

// The gaps that the selection shares, measured after the canvas draws a change.
const useGaps = (
  keys: string[],
  operations: ReturnType<typeof useOperations>,
): Gaps => {
  const nodes = Schematic.useNodes({ keys });
  const configs = Schematic.useConfigs({ keys });
  const [gaps, setGaps] = useState<Gaps>(NO_GAPS);
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      const next = operations(keys)?.sharedGaps() ?? NO_GAPS;
      setGaps((prev) => (prev.x === next.x && prev.y === next.y ? prev : next));
    });
    return () => cancelAnimationFrame(frame);
  }, [operations, keys, nodes, configs]);
  return gaps;
};

/**
 * Aligns, spaces, and rotates several symbols, and resets the paths of lines. A typed
 * gap places the symbols exactly. A drag on a gap moves by grid steps, or freely while
 * the person holds ⌥.
 */
export const ArrangeTab = ({
  configs,
  total,
  keys,
  movable,
  alignable,
  rotatable,
}: ArrangeTabProps): ReactElement => {
  const key = Schematic.useKey();
  const { beginTransaction } = Schematic.useDispatch();
  const arrange = useArrange();
  const operations = useOperations();
  const handleChange = useChange();
  const gaps = useGaps(keys, operations);
  const alt = Triggers.useHeldRef({ triggers: ALT, loose: true });
  const drag = useRef<Drag | null>(null);
  // The gap that a drag sets, shown until the drag ends.
  const [live, setLive] = useState<{ dir: direction.Direction; gap: number } | null>(
    null,
  );
  const shownOf = (dir: direction.Direction): number | undefined =>
    live?.dir === dir ? live.gap : (gaps[dir] ?? undefined);
  const handleDragStart = (dir: direction.Direction): void => {
    const shown = shownOf(dir);
    const spread = operations(keys)?.beginSpread(dir, shown);
    // The handle scrubs from the value that the field shows, or zero when Mixed.
    if (spread != null)
      drag.current = { dir, from: shown ?? 0, spread, tx: beginTransaction({ key }) };
  };
  const handleGapChange = (dir: direction.Direction, value: number): void => {
    const d = drag.current;
    if (d?.dir !== dir) {
      operations(keys)?.setGap(dir, value);
      return;
    }
    let change = value - d.from;
    if (!alt.current.held)
      change = Math.round(change / Diagram.snap.GRID) * Diagram.snap.GRID;
    setLive({ dir, gap: Math.round(d.spread(change)) });
  };
  const handleDragEnd = (): void => {
    void drag.current?.tx.commit({ gathers: true });
    drag.current = null;
    setLive(null);
  };
  const lines = linesOf(configs);
  return (
    <Form.Sections x>
      {(alignable || rotatable) && (
        <Form.Section title="Arrange">
          {alignable && (
            <Input.Item label="Align">
              <Flex.Box x>
                <Button.Button
                  tooltip="Align symbols vertically"
                  onClick={() => arrange("alignMiddle", keys)}
                >
                  <Icon.Align.YCenter />
                </Button.Button>
                <Button.Button
                  tooltip="Align symbols horizontally"
                  onClick={() => arrange("alignCenter", keys)}
                >
                  <Icon.Align.XCenter />
                </Button.Button>
                <Divider.Divider direction="y" />
                <Button.Button
                  tooltip="Align symbols left"
                  onClick={() => arrange("alignLeft", keys)}
                >
                  <Icon.Align.Left />
                </Button.Button>
                <Button.Button
                  tooltip="Align symbols top"
                  onClick={() => arrange("alignTop", keys)}
                >
                  <Icon.Align.Top />
                </Button.Button>
                <Button.Button
                  tooltip="Align symbols bottom"
                  onClick={() => arrange("alignBottom", keys)}
                >
                  <Icon.Align.Bottom />
                </Button.Button>
                <Button.Button
                  tooltip="Align symbols right"
                  onClick={() => arrange("alignRight", keys)}
                >
                  <Icon.Align.Right />
                </Button.Button>
              </Flex.Box>
            </Input.Item>
          )}
          {movable.length >= 2 && (
            <Input.Item label="Spacing">
              <Flex.Box x align="center">
                {GAPS.map(({ dir, label, space }) => (
                  <Flex.Box key={dir} pack>
                    <Button.Button
                      tooltip={
                        movable.length >= 3
                          ? space
                          : "Select three or more to space evenly"
                      }
                      disabled={movable.length < 3}
                      onClick={() =>
                        arrange(dir === "x" ? "spaceAcross" : "spaceDown", keys)
                      }
                    >
                      {dir === "x" ? <Icon.Distribute.X /> : <Icon.Distribute.Y />}
                    </Button.Button>
                    <Input.Numeric
                      aria-label={label}
                      value={shownOf(dir)}
                      placeholder="Mixed"
                      onChange={(v) => handleGapChange(dir, v)}
                      onDragStart={() => handleDragStart(dir)}
                      onDragEnd={handleDragEnd}
                      endContent="px"
                      integer
                      dragScale={GAP_DRAG_SCALE}
                    />
                  </Flex.Box>
                ))}
              </Flex.Box>
            </Input.Item>
          )}
          {rotatable && (
            <Input.Item label="Rotate">
              <Flex.Box x>
                <Button.Button
                  tooltip="Rotate symbols clockwise"
                  onClick={() => arrange("rotateEachRight", keys)}
                >
                  <Icon.RotateGroup.CW />
                </Button.Button>
                <Button.Button
                  tooltip="Rotate symbols counterclockwise"
                  onClick={() => arrange("rotateEachLeft", keys)}
                >
                  <Icon.RotateGroup.CCW />
                </Button.Button>
              </Flex.Box>
            </Input.Item>
          )}
          {movable.length >= 2 && (
            <Input.Item label="Rotate selection">
              <Flex.Box x>
                <Button.Button
                  tooltip="Rotate selection clockwise"
                  onClick={() => arrange("rotateTogetherRight", keys)}
                >
                  <Icon.RotateAroundCenter.CW />
                </Button.Button>
                <Button.Button
                  tooltip="Rotate selection counterclockwise"
                  onClick={() => arrange("rotateTogetherLeft", keys)}
                >
                  <Icon.RotateAroundCenter.CCW />
                </Button.Button>
              </Flex.Box>
            </Input.Item>
          )}
        </Form.Section>
      )}
      {lines.size > 0 && (
        <LineRouteSection
          configs={lines}
          onChange={handleChange}
          note={<Reach count={lines.size} total={total} />}
        />
      )}
    </Form.Sections>
  );
};
