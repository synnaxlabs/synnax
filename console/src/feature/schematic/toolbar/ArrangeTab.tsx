// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Diagram, Schematic } from "@synnaxlabs/pluto";
import { deep, type direction, xy } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useRef, useState } from "react";

import { ARRANGE_COMMANDS } from "@/feature/schematic/commands";
import { LineRouteSection, linesOf } from "@/feature/schematic/toolbar/LineSections";
import type { TabProps } from "@/feature/schematic/toolbar/tab";

// An eighth of the default drag speed of a numeric field.
const GAP_DRAG_SCALE = { x: 1.25, y: 0.125 };

const GAPS = [
  { dir: "x", label: "Gap across", command: "spaceAcross" },
  { dir: "y", label: "Gap down", command: "spaceDown" },
] as const;

interface ArrangeButton {
  command: Schematic.Arrange.Command;
  tooltip: string;
  icon: ReactElement;
}

const alignButton = (
  command: Schematic.Arrange.Command & keyof typeof ARRANGE_COMMANDS,
  tooltip: string,
): ArrangeButton => ({ command, tooltip, icon: ARRANGE_COMMANDS[command].icon });

const ALIGN_CENTERS = [
  alignButton("alignMiddle", "Align symbols vertically"),
  alignButton("alignCenter", "Align symbols horizontally"),
];

const ALIGN_EDGES = [
  alignButton("alignLeft", "Align symbols left"),
  alignButton("alignTop", "Align symbols top"),
  alignButton("alignBottom", "Align symbols bottom"),
  alignButton("alignRight", "Align symbols right"),
];

const ROTATE_EACH: ArrangeButton[] = [
  {
    command: "rotateEachRight",
    tooltip: "Rotate symbols clockwise",
    icon: <Icon.RotateGroup.CW />,
  },
  {
    command: "rotateEachLeft",
    tooltip: "Rotate symbols counterclockwise",
    icon: <Icon.RotateGroup.CCW />,
  },
];

const ROTATE_TOGETHER: ArrangeButton[] = [
  {
    command: "rotateTogetherRight",
    tooltip: "Rotate selection clockwise",
    icon: <Icon.RotateAroundCenter.CW />,
  },
  {
    command: "rotateTogetherLeft",
    tooltip: "Rotate selection counterclockwise",
    icon: <Icon.RotateAroundCenter.CCW />,
  },
];

interface Drag {
  dir: direction.Direction;
  /** The value that the drag handle scrubs from. */
  from: number;
  spread: (change: number) => number;
}

/** @returns whether the Arrange tab has a field for the selection. */
export const hasArrange = (
  configs: Map<string, Schematic.ElementConfig>,
  { alignable, rotatable }: Schematic.Arrange.Targets,
): boolean => alignable || rotatable || linesOf(configs).size > 0;

export interface ArrangeTabProps extends TabProps, Schematic.Arrange.Targets {
  /** The keys of the selection. */
  keys: string[];
}

// What the gaps depend on: the name of each symbol, which its label draws, and its
// offset from the first symbol. A drag of the whole selection changes neither.
const useGapInputs = Schematic.Scope.bindHook(
  Schematic.createSelector<[string, xy.XY][], Schematic.KeysParams>(
    ({ nodes }, { keys }) => {
      const picked = nodes.filter(({ key }) => keys.includes(key));
      return picked.map(({ name, position }) => [
        name,
        xy.sub(position, picked[0].position),
      ]);
    },
    deep.equal,
  ),
);

// The gaps that the selection shares, measured after the canvas draws a change.
const useGaps = (
  keys: string[],
  arrange: ReturnType<typeof Schematic.useArrange>,
): Schematic.Arrange.Gaps => {
  const inputs = useGapInputs({ keys });
  const configs = Schematic.useConfigs({ keys });
  const [gaps, setGaps] = useState(Schematic.Arrange.NO_GAPS);
  useEffect(() => {
    const frame = requestAnimationFrame(() => {
      const next = arrange(keys)?.sharedGaps() ?? Schematic.Arrange.NO_GAPS;
      setGaps((prev) => (prev.x === next.x && prev.y === next.y ? prev : next));
    });
    return () => cancelAnimationFrame(frame);
  }, [arrange, keys, inputs, configs]);
  return gaps;
};

interface ButtonsProps {
  buttons: ArrangeButton[];
  /** The keys of the selection. */
  keys: string[];
}

const Buttons = ({ buttons, keys }: ButtonsProps): ReactElement[] => {
  const arrange = Schematic.useArrange();
  return buttons.map(({ command, tooltip, icon }) => (
    <Button.Button
      key={command}
      tooltip={tooltip}
      onClick={() => arrange(keys)?.run(command)}
    >
      {icon}
    </Button.Button>
  ));
};

/** RotateField turns each of the keys in place. */
export const RotateField = ({ keys }: Pick<ButtonsProps, "keys">): ReactElement => (
  <Input.Item label="Rotate">
    <Flex.Box x>
      <Buttons buttons={ROTATE_EACH} keys={keys} />
    </Flex.Box>
  </Input.Item>
);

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
  const arrange = Schematic.useArrange();
  const gaps = useGaps(keys, arrange);
  const modifiers = Cursor.useModifiersRef();
  const drag = useRef<Drag | null>(null);
  // The gap that a drag sets, shown until the drag ends.
  const [live, setLive] = useState<{ dir: direction.Direction; gap: number } | null>(
    null,
  );
  const shownOf = (dir: direction.Direction): number | undefined =>
    live?.dir === dir ? live.gap : (gaps[dir] ?? undefined);
  const handleDragStart = (dir: direction.Direction): void => {
    const shown = shownOf(dir);
    const spread = arrange(keys)?.beginSpread(dir, shown);
    // The handle scrubs from the value that the field shows, or zero when Mixed.
    if (spread != null) drag.current = { dir, from: shown ?? 0, spread };
  };
  const handleGapChange = (dir: direction.Direction, value: number): void => {
    const d = drag.current;
    if (d?.dir !== dir) {
      arrange(keys)?.setGap(dir, value);
      return;
    }
    let change = value - d.from;
    if (!modifiers.current.altKey)
      change = Math.round(change / Diagram.snap.GRID) * Diagram.snap.GRID;
    setLive({ dir, gap: Math.round(d.spread(change)) });
  };
  const handleDragEnd = (): void => {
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
                <Buttons buttons={ALIGN_CENTERS} keys={keys} />
                <Divider.Divider direction="y" />
                <Buttons buttons={ALIGN_EDGES} keys={keys} />
              </Flex.Box>
            </Input.Item>
          )}
          {movable.length >= 2 && (
            <Input.Item label="Spacing">
              <Flex.Box x align="center">
                {GAPS.map(({ dir, label, command }) => (
                  <Flex.Box key={dir} pack>
                    <Button.Button
                      tooltip={
                        movable.length >= 3
                          ? ARRANGE_COMMANDS[command].commandName
                          : "Select three or more to space evenly"
                      }
                      disabled={movable.length < 3}
                      onClick={() => arrange(keys)?.run(command)}
                    >
                      {ARRANGE_COMMANDS[command].icon}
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
          {rotatable && <RotateField keys={keys} />}
          {movable.length >= 2 && (
            <Input.Item label="Rotate selection">
              <Flex.Box x>
                <Buttons buttons={ROTATE_TOGETHER} keys={keys} />
              </Flex.Box>
            </Input.Item>
          )}
        </Form.Section>
      )}
      {lines.size > 0 && <LineRouteSection configs={lines} total={total} />}
    </Form.Sections>
  );
};
