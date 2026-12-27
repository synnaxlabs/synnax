// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { id, xy } from "@synnaxlabs/x";

import { Edge } from "@/schematic/edge";
import { Node } from "@/schematic/node";
import { wall } from "@/schematic/wall";
import { Diagram } from "@/vis/diagram";

/** Accessory is a kind of part that a tank takes. */
export type Accessory = "coil" | "jacket" | "agitator";
type Preset = Exclude<Accessory, "agitator">;
const COVERAGE = 75;

/** Host is a tank that takes accessories. */
export type Host = schematic.Node & { config: schematic.TankNodeConfig };

/** isHost returns whether the node is a tank that takes accessories, not a jacket. */
export const isHost = (n: schematic.Node): n is Host =>
  n.config.variant === "tank" && !Node.Tank.isJacket(n.config);

/** kindOf returns the accessory that the node draws, if any. */
export const kindOf = ({ config }: schematic.Node): Accessory | undefined => {
  if (Node.Tank.isJacket(config)) return "jacket";
  if (config.variant !== "symbol" || config.spec.type !== "builtin") return;
  if (config.spec.name === "immersion_coil") return "coil";
  return Node.definitionOf(config.spec)?.mounted === true ? "agitator" : undefined;
};

const partOf = (tank: Host, parent: string, kind: Preset): schematic.Node => {
  const key = id.create();
  if (kind === "jacket") {
    const { position, ...shape } = Node.Tank.jacketOf(
      tank.position,
      tank.config,
      COVERAGE,
    );
    return schematic.nodeZ.parse({
      key,
      parent,
      position,
      zIndex: Math.max(tank.zIndex - 1, -32768),
      config: { variant: "tank", ...shape, jacketCoverage: COVERAGE },
    });
  }
  const { position, scale } = Node.Coil.placeIn(tank.position, tank.config.dimensions);
  return schematic.nodeZ.parse({
    key,
    parent,
    position,
    config: {
      variant: "symbol",
      spec: { type: "builtin", name: "immersion_coil" },
      scale,
    },
  });
};

const boxOf = (key: string, tank: Host, part: schematic.Node) => ({
  key,
  parent: tank.parent,
  name: "Tank assembly",
  zIndex: -1,
  config: { variant: Node.GroupBox.VARIANT, assembly: true },
  position: {
    x: Math.min(tank.position.x, part.position.x) - Node.GroupBox.PADDING,
    y: Math.min(tank.position.y, part.position.y) - Node.GroupBox.TOP_PADDING,
  },
});

/** Expand only new placements. Saved symbols and copies keep their original ports. */
export const placement = (
  node: Pick<schematic.Node, "key" | "name" | "position" | "config" | "parent">,
): schematic.Action[] => {
  const { config, key, name: nodeName, position, parent } = node;
  if (config.variant !== "symbol" || config.spec.type !== "builtin")
    return [schematic.setNode({ node })];
  const { name } = config.spec;
  if (name !== "heat_exchanger_jacketed" && name !== "heat_exchanger_coil")
    return [schematic.setNode({ node })];
  const tank: Host = {
    key: id.create(),
    name: nodeName,
    position,
    parent,
    locked: false,
    zIndex: 0,
    config: Node.createConfig({
      variant: "tank",
      label: config.label,
      heads: "dished",
      strokeColor: config.color,
    }),
  };
  const part = partOf(
    tank,
    key,
    name === "heat_exchanger_jacketed" ? "jacket" : "coil",
  );
  return [
    schematic.setNode({ node: boxOf(key, tank, part) }),
    schematic.setNode({ node: { ...tank, parent: key } }),
    schematic.setNode({ node: part }),
  ];
};

const ownerOf = (tank: Host, nodes: readonly schematic.Node[]): string | undefined =>
  tank.parent != null &&
  nodes.some((n) => n.key === tank.parent && Node.GroupBox.isAssembly(n.config))
    ? tank.parent
    : undefined;

// Prefer the free center mount. A free point beside a pipe stays clear of its fillets.
const mountOf = (tank: Host, edges: readonly schematic.Edge[]) => {
  const held = new Map<string, number>();
  for (const edge of edges)
    for (const { node, param } of [edge.source, edge.target])
      if (node === tank.key)
        held.set(param, Math.max(held.get(param) ?? 0, wall.halfOf(edge)));
  const points = Object.entries(Node.Tank.placed(tank.config.nozzles)).filter(
    ([, n]) => n.edge === "top",
  );
  const width = tank.config.dimensions.width;
  const half = Edge.Lines.tubeWidth(Edge.REGISTRY.pipe.defaultConfig().strokeWidth) / 2;
  for (const share of [0.5, 0.25, 0.75]) {
    const spot = Node.Tank.spot({
      outline: tank.config,
      cursor: { x: width * share, y: 0 },
      origin: tank.position,
      pull: 0,
      reach: tank.config.dimensions.height,
      half,
    });
    if (spot == null || spot.nozzle.edge !== "top") continue;
    const distance = (at: number) => Math.abs(at - spot.nozzle.at) * width;
    if (
      points.some(
        ([key, n]) =>
          (held.has(key) || n.blind) &&
          distance(n.at) <= Node.Tank.clearance(half, held.get(key) ?? half),
      )
    )
      continue;
    const match = points.find(([, n]) => distance(n.at) < 0.01);
    return { spot, held: new Set(held.keys()), param: match?.[0] };
  }
  return null;
};

/** accessoriesOf returns the parts that the tank has, and whether an agitator fits. */
export const accessoriesOf = (
  tank: Host,
  nodes: readonly schematic.Node[],
  edges: readonly schematic.Edge[],
) => {
  const parent = ownerOf(tank, nodes);
  const parts =
    parent == null ? [] : nodes.filter((n) => n.parent === parent).map(kindOf);
  return {
    hasJacket: parts.includes("jacket"),
    hasCoil: parts.includes("coil"),
    hasAgitator: parts.includes("agitator"),
    canMount: mountOf(tank, edges) != null,
  };
};

const agitator = (tank: Host, parent: string, edges: readonly schematic.Edge[]) => {
  const mount = mountOf(tank, edges);
  if (mount == null) return null;
  const { spot, held } = mount;
  const key = id.create();
  const param = mount.param ?? id.create();
  const actions: schematic.Action[] = [];
  if (mount.param == null) {
    const nozzles = Node.Tank.add(tank.config.nozzles, held, param, spot.nozzle);
    actions.push(
      ...schematic.setChanged({
        key: tank.key,
        base: tank.config,
        next: { ...tank.config, nozzles },
      }),
    );
  }
  const neck = Diagram.snap.GRID;
  const center = xy.translate(tank.position, spot.point);
  const position = xy.sub(
    { x: center.x, y: center.y - neck },
    Node.mountOf({ type: "builtin", name: "agitator" })!,
  );
  const node = schematic.nodeZ.parse({
    key,
    position,
    parent,
    config: {
      variant: "symbol",
      spec: { type: "builtin", name: "agitator" },
      shaftLength: Math.min(
        10000,
        neck + Math.round(tank.config.dimensions.height * 0.72),
      ),
    },
  });
  actions.push(
    schematic.addEdge({
      edge: {
        key: id.create(),
        source: { node: key, param: "4" },
        target: { node: tank.key, param },
        config: { ...Edge.REGISTRY.pipe.defaultConfig(), bends: [], segments: [] },
      },
    }),
  );
  return { node, actions };
};

/**
 * attach returns the actions that add an accessory to the tank, in the assembly that
 * holds the tank or in a new one.
 */
export const attach = (
  tank: Host,
  kind: Accessory,
  nodes: readonly schematic.Node[],
  edges: readonly schematic.Edge[],
): schematic.Action[] => {
  if (kind === "coil" && !Node.Coil.fits(tank.config)) return [];
  const owner = ownerOf(tank, nodes);
  if (owner != null && nodes.some((n) => n.parent === owner && kindOf(n) === kind))
    return [];
  const parent = owner ?? id.create();
  const part =
    kind === "agitator"
      ? agitator(tank, parent, edges)
      : { node: partOf(tank, parent, kind), actions: [] };
  if (part == null) return [];
  const actions: schematic.Action[] = [];
  if (owner == null)
    actions.push(
      schematic.setNode({ node: boxOf(parent, tank, part.node) }),
      schematic.set({ path: ["nodes", tank.key, "parent"], value: parent }),
    );
  actions.push(schematic.setNode({ node: part.node }), ...part.actions);
  return actions;
};
