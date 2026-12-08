// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { xy } from "@synnaxlabs/x";
import { useReactFlow } from "@xyflow/react";
import type { ReactElement } from "react";

import { Edge } from "@/schematic/edge";
import type { ElementConfig } from "@/schematic/element";
import { useContext } from "@/schematic/menu/context";
import { useAllConfigs, useSingleDispatch } from "@/schematic/queries";

/** Placement is where the copies of a line's label sit. */
interface Placement {
  key: string;
  positions: schematic.EdgeLabelPosition[];
}

type Pipe = Extract<ElementConfig, { bends: xy.XY[] }>;

interface Reshaped {
  key: string;
  config: Pipe;
  bends: xy.XY[];
}

const STUB = Edge.Route.DEFAULT_OPTIONS.stub;

// Each cut adds a point, so the scan steps over it.
const cutAll = (from: xy.XY[]): xy.XY[] | null => {
  let points = from;
  let changed = false;
  for (let i = 1; i <= points.length - 2; i++) {
    const toggled = Edge.Pen.toggleCorner(points, i, STUB);
    if (toggled == null || !toggled.cut) continue;
    points = toggled.points;
    changed = true;
    i++;
  }
  return changed ? points : null;
};

// Squaring changes how many points a path has, so each one starts the scan again.
const squareAll = (from: xy.XY[]): xy.XY[] | null => {
  let points = from;
  let changed = false;
  for (let i = 1; i <= points.length - 2; i++) {
    const toggled = Edge.Pen.toggleCorner(points, i, STUB);
    if (toggled == null || toggled.cut) continue;
    points = toggled.points;
    changed = true;
    i = 0;
  }
  return changed ? points : null;
};

/**
 * The items that reshape the lines a schematic menu acts on. One line gets the items
 * for the place the person pressed: add or remove a label copy, and cut or square the
 * corner. Several lines get "Make corners 45°" and "Make corners square". Both get
 * "Route automatically" when a line has a drawn path. Renders nothing for other
 * targets or in view mode.
 */
export const LineItems = (): ReactElement | null => {
  const { editable, target: menuTarget, keys, pointed } = useContext();
  const flow = useReactFlow();
  const lines = Edge.Lines.useStore("Schematic.Menu.LineItems");
  const one = menuTarget === "line";
  const target = Edge.Lines.useLine(one ? (pointed?.edge ?? "") : "");
  const configs = useAllConfigs();
  const dispatch = useSingleDispatch();
  if (!editable || (!one && menuTarget !== "lines")) return null;
  const pipeOf = (key: string): Pipe | undefined => {
    const config = configs[key];
    return config != null && "bends" in config ? config : undefined;
  };
  const drawn = keys.flatMap((key) => {
    const config = pipeOf(key);
    if (config == null) return [];
    const { bends, segments } = config;
    return bends.length > 0 || segments.length > 0 ? [{ key, config }] : [];
  });
  const toggled =
    pointed?.corner == null || target == null
      ? null
      : Edge.Pen.toggleCorner(target.points, pointed.corner, STUB);
  const positions = target == null ? undefined : pipeOf(target.key)?.label.positions;
  const copy = pointed?.copy == null ? undefined : target?.labels[pointed.copy];
  const addable =
    target?.labelGroup != null && positions != null && pointed?.copy == null;
  const removable = copy != null && copy.index >= 0 && copy.copies > 1;
  const selected = new Set(keys);
  const reshape = (all: (from: xy.XY[]) => xy.XY[] | null): Reshaped[] =>
    one
      ? []
      : lines.get().flatMap((line) => {
          const config = selected.has(line.key) ? pipeOf(line.key) : undefined;
          const points = config == null ? null : all(line.points);
          return config == null || points == null
            ? []
            : [{ key: line.key, config, bends: points.slice(1, -1) }];
        });
  const cuts = reshape(cutAll);
  const squares = reshape(squareAll);
  const dispatchBends = (changes: Reshaped[]): void =>
    dispatch(
      changes.flatMap(({ key, config, bends }) =>
        schematic.setChanged({
          key,
          base: config,
          next: { ...config, bends, segments: [] },
        }),
      ),
    );
  const place = (placements: Placement[]): void =>
    dispatch(
      placements.flatMap(({ key, positions }) => {
        const config = pipeOf(key);
        if (config == null) return [];
        return schematic.setChanged({
          key,
          base: config,
          next: { ...config, label: { ...config.label, positions } },
        });
      }),
    );
  const handleRoute = (): void =>
    dispatchBends(drawn.map(({ key, config }) => ({ key, config, bends: [] })));
  const handleToggleCorner = (bends: xy.XY[]): void => {
    const config = pointed == null ? undefined : pipeOf(pointed.edge);
    if (pointed == null || config == null) return;
    dispatchBends([{ key: pointed.edge, config, bends }]);
  };
  const handleAdd = (): void => {
    if (target == null || pointed == null || positions == null) return;
    const at = flow.screenToFlowPosition(pointed.client);
    const added = {
      along: Edge.Lines.alongOf(target.points, at),
      below: Edge.Lines.belowOf(target.points, at),
    };
    if (positions.length > 0) {
      place([{ key: target.key, positions: [...positions, added] }]);
      return;
    }
    // The copy the layout placed stays where it is.
    const placed = lines
      .get()
      .flatMap((l) =>
        l.labels
          .filter((c) => c.group === target.labelGroup && c.index < 0)
          .map((c) => ({ key: l.key, position: { along: c.along, below: c.below } })),
      )
      .at(0);
    if (placed == null) place([{ key: target.key, positions: [added] }]);
    else if (placed.key === target.key)
      place([{ key: target.key, positions: [placed.position, added] }]);
    else
      place([
        { key: placed.key, positions: [placed.position] },
        { key: target.key, positions: [added] },
      ]);
  };
  const handleRemove = (): void => {
    if (target == null || copy == null || positions == null) return;
    place([
      { key: target.key, positions: positions.filter((_, i) => i !== copy.index) },
    ]);
  };
  return (
    <>
      {addable && (
        <Menu.Item itemKey="addLabel" onClick={handleAdd}>
          <Icon.Add />
          Add label here
        </Menu.Item>
      )}
      {removable && (
        <Menu.Item itemKey="removeLabel" onClick={handleRemove}>
          <Icon.Delete />
          Remove label
        </Menu.Item>
      )}
      {toggled != null && (
        <Menu.Item
          itemKey="corner"
          onClick={() => handleToggleCorner(toggled.points.slice(1, -1))}
        >
          <Icon.Angle />
          {toggled.cut ? "Make corner 45°" : "Make corner square"}
        </Menu.Item>
      )}
      {cuts.length > 0 && (
        <Menu.Item itemKey="corners" onClick={() => dispatchBends(cuts)}>
          <Icon.Angle />
          Make corners 45°
        </Menu.Item>
      )}
      {squares.length > 0 && (
        <Menu.Item itemKey="squareCorners" onClick={() => dispatchBends(squares)}>
          <Icon.Angle />
          Make corners square
        </Menu.Item>
      )}
      {drawn.length > 0 && (
        <Menu.Item itemKey="route" onClick={handleRoute}>
          <Icon.Auto />
          Route automatically
        </Menu.Item>
      )}
    </>
  );
};
