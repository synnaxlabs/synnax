// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { patch, xy } from "@synnaxlabs/x";

import { isAssembly, isHost, kindOf } from "@/schematic/assembly/actions";
import {
  coilOf,
  fitCoil,
  fitsCoil,
  JACKET_GAP,
  jacketOf,
  type Tank,
} from "@/schematic/assembly/geometry";
import { outlineOf, placed, pointOf } from "@/schematic/node/vessels/tank/nozzles";

const affected = (a: schematic.Action): string | undefined => {
  if (a.type === "remove_node") return a.removeNode.key;
  if (a.type !== "set" && a.type !== "remove") return;
  const path = patch.pathOf(a);
  if (path[0] !== "nodes" || (path[2] !== "config" && path[2] !== "parent")) return;
  return path[1];
};

const mountAt = ({ config }: Tank, param: string) => {
  const nozzle = placed(config.nozzles)[param];
  if (nozzle == null) return;
  return pointOf(config.dimensions, outlineOf(config), nozzle);
};

// Keep a coil's own settings and a jacket's level independent of the tank. The
// agitator follows its nozzle without changing the dimensions of the drive or blade.
const fit = (
  part: schematic.Node,
  tank: Tank,
  previous: Tank,
  edges: schematic.Edge[],
  out: schematic.Action[],
) => {
  const { key, config: base } = part;
  const move = (position: xy.XY) => {
    if (!xy.equals(position, part.position))
      out.push(schematic.setNodePosition({ key, position }));
  };
  if (base.variant === "tank" && base.jacketCoverage != null) {
    const { position, ...shape } = jacketOf(tank, base.jacketCoverage);
    move(position);
    out.push(...schematic.setChanged({ key, base, next: { ...base, ...shape } }));
    return;
  }
  if (base.variant !== "symbol") return;
  const kind = kindOf(part);
  if (kind === "coil") {
    const { width, height } = tank.config.dimensions;
    if (
      width === previous.config.dimensions.width &&
      height === previous.config.dimensions.height
    )
      return;
    const { position, scale } = coilOf(tank);
    move(position);
    out.push(...schematic.setChanged({ key, base, next: { ...base, scale } }));
  } else if (kind === "agitator") {
    const edge = edges.find(
      ({ source, target }) =>
        (source.node === part.key && target.node === tank.key) ||
        (target.node === part.key && source.node === tank.key),
    );
    if (edge == null) return;
    const { param } = edge.source.node === tank.key ? edge.source : edge.target;
    const before = mountAt(previous, param);
    const after = mountAt(tank, param);
    if (before != null && after != null)
      move(xy.translate(part.position, xy.sub(after, before)));
  }
};

/** reflow fits accessories to a resized tank and dissolves incomplete assemblies. */
export const reflow = (
  current: schematic.Schematic,
  actions: schematic.Action[],
): schematic.Action[] => {
  const touched = new Set(actions.map(affected).filter((k) => k != null));
  if (touched.size === 0) return actions;
  const owners = new Set<string>();
  const jackets: Tank[] = [];
  for (const node of current.nodes) {
    if (!touched.has(node.key)) continue;
    if (node.parent != null) owners.add(node.parent);
    if (node.config.variant === "tank" && node.config.jacketCoverage != null)
      jackets.push({ ...node, config: node.config });
  }
  const groups = current.nodes.filter((n) => owners.has(n.key) && isAssembly(n.config));
  if (groups.length === 0 && jackets.length === 0) return actions;
  const { next } = schematic.reduceAll(current, actions);
  const out = [...actions];
  for (const { key } of groups) {
    const members = next.nodes.filter((n) => n.parent === key);
    if (!next.nodes.some((n) => n.key === key)) continue;
    const hosts = members.filter(isHost);
    if (hosts.length !== 1 || members.length === 1) {
      out.push(schematic.removeNode({ key }));
      continue;
    }
    let [tank] = hosts;
    if (!fitsCoil(tank.config) && members.some((m) => kindOf(m) === "coil")) {
      const config = {
        ...tank.config,
        dimensions: fitCoil(tank.config.dimensions, tank.config.shape),
      };
      out.push(
        ...schematic.setChanged({ key: tank.key, base: tank.config, next: config }),
      );
      tank = { ...tank, config };
    }
    const previous = current.nodes.find((n) => n.key === tank.key);
    if (previous == null || !isHost(previous)) continue;
    for (const part of members)
      if (part.key !== tank.key && (touched.has(tank.key) || touched.has(part.key)))
        fit(part, tank, previous, next.edges, out);
  }
  // A detached jacket keeps its bottom in place. The last coverage and height
  // give the height of the vessel it used to surround.
  for (const old of jackets) {
    if (groups.some((n) => n.key === old.parent)) continue;
    const { key } = old;
    const base = next.nodes.find((n) => n.key === key)?.config;
    if (
      base?.variant !== "tank" ||
      base.jacketCoverage == null ||
      base.jacketCoverage === old.config.jacketCoverage
    )
      continue;
    const previous = old.config.dimensions.height;
    const height =
      JACKET_GAP +
      ((previous - JACKET_GAP) * base.jacketCoverage) / old.config.jacketCoverage!;
    out.push(
      schematic.setNodePosition({
        key,
        position: xy.translate(old.position, { x: 0, y: previous - height }),
      }),
      ...schematic.setChanged({
        key,
        base,
        next: { ...base, dimensions: { ...base.dimensions, height } },
      }),
    );
  }
  return out;
};
