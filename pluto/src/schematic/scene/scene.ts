// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { box, dimensions, primitive, xy } from "@synnaxlabs/x";
import type { InternalNode } from "@xyflow/react";

import { Edge } from "@/schematic/edge";
import { type ElementConfig, inheritedColor } from "@/schematic/element";
import type { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import type { Text } from "@/text";
import { Diagram } from "@/vis/diagram";

/** Scene is the symbols and lines of a schematic as the layout of its lines reads
 * them. */
export interface Scene extends Pick<Edge.Lines.LayoutParams, "pipes" | "join"> {
  bodies: Map<string, Edge.Lines.Body>;
}

export interface CreateParams {
  nodes: ReadonlyMap<string, InternalNode>;
  edges: schematic.Edge[];
  /** configs holds the config of each symbol. */
  configs: ReadonlyMap<string, ElementConfig>;
  /** ends is the look of the ends of every symbol that sets none. */
  ends: schematic.Schematic["ends"];
  occupied: ReturnType<typeof Node.Handle.occupiedOf>;
  keepouts: ReadonlyMap<string, Keepout.Part[]>;
  traces: ReadonlyMap<string, Node.GroupBox.Trace>;
  starts: ReadonlyMap<string, Node.Handle.Starts>;
  /** resolveText resolves how the label of a line draws. */
  resolveText: ReturnType<typeof Text.useResolve>;
  /** lines holds the lines and labels that a person draws and drags. */
  lines: Pick<Edge.Lines.Store, "draft" | "dragged" | "slid">;
}

/** DRAFT_TARGET is the key of the body at the free end of a line a person draws. */
const DRAFT_TARGET = "pluto-lines-draft-target";

/**
 * wallOf returns the wall of a container as lines see it, centered on the box of its
 * node, or undefined for any other node. A custom outline takes the trace of what it
 * draws.
 */
const wallOf = (
  config: Node.Config,
  at: box.Box,
  trace: Node.GroupBox.Trace | undefined,
): Edge.Lines.Wall | undefined => {
  if (!Node.GroupBox.isContainer(config)) return undefined;
  const { width, height } = config.wall.dimensions;
  const origin = xy.translate(box.center(at), { x: -width / 2, y: -height / 2 });
  return {
    kind: config.wall.kind,
    rings: Node.GroupBox.boundaryOf(config.wall, origin, trace),
  };
};

/** armsOf returns the open arms that a tee draws until enough lines meet at it. */
const armsOf = (
  node: InternalNode,
  config: Node.Config,
  { lines, occupied }: CreateParams,
): Edge.Lines.Body["arms"] => {
  if (!Node.isJunction(config) || lines.draft()?.heals === node.id) return undefined;
  const { spec } = config;
  // Automatic tees and line ends are crosses with unused ports.
  const full = spec.type === "builtin" && spec.name === "cross_junction" ? 1 : 3;
  if ((occupied.get(node.id)?.size ?? 0) >= full) return undefined;
  return Diagram.portsOf(node.internals).map((p) => p.orientation);
};

const bodyOf = (
  node: InternalNode,
  config: Node.Config,
  params: CreateParams,
): Edge.Lines.Body => {
  const { ends, keepouts, traces } = params;
  const nodeBox = Diagram.internalNodeBox(node);
  return {
    key: node.id,
    box: nodeBox,
    routing: Node.routingOf(config),
    keepouts: (keepouts.get(node.id) ?? []).map((k) => ({
      box: box.translate(k.box, node.internals.positionAbsolute),
      drawing: k.drawing,
    })),
    fitting: Node.isJunction(config) ? Node.teeLookOf(config, ends) : undefined,
    arms: armsOf(node, config, params),
    wall: wallOf(config, nodeBox, traces.get(node.id)),
    inline: Node.isInline(config),
  };
};

const pointBody = (
  key: string,
  at: xy.XY,
  routing: Edge.Lines.Body["routing"],
): Edge.Lines.Body => ({
  key,
  box: box.construct(at, dimensions.ZERO),
  routing,
  keepouts: [],
});

/**
 * fittingOf returns what a pipe draws where it meets the port of a symbol. A line part
 * takes the pipe to its center and draws its own look, and a tee's look draws on its
 * arms. A symbol that draws its own ends takes none, as a plate exchanger flanges its
 * ports and an agitator draws the flange it stands on. Where the symbol draws the faces
 * of its flanges, a flanged pipe draws only its own ring. A tank draws the neck of its
 * nozzle and the flange on its face in its own color, and the pipe and any other look
 * begin at the face, which the tank reports. A jacketed pipe's inner tube runs on into
 * the tank, so it still draws from its handle.
 */
const fittingOf = (
  { node, param: port }: schematic.Edge["source"],
  at: xy.XY,
  draw: Edge.Draw,
  { configs, ends, starts }: CreateParams,
): Pick<Edge.Lines.End, "fitting" | "start" | "face" | "overlap"> => {
  const config = configs.get(node) as Node.Config | undefined;
  if (config?.variant === "tank") {
    const start = starts.get(node)?.().get(port);
    if (start == null) return {};
    const point = xy.translate(at, start);
    // A live level reaches the nozzle face. Only overlap enough to seal the seam.
    const live = primitive.isNonZero(config.channel) && !config.levelHidden;
    const face =
      draw === "jacketed" ? {} : { face: point, overlap: live ? 0.5 : undefined };
    const look = config.nozzles?.[port]?.ends ?? config.ends ?? ends;
    if (look == null || look === "plain" || look === "flanged") return face;
    return { ...face, fitting: look, start: point };
  }
  if (config?.variant !== "symbol" || Node.routingOf(config) !== "around") return {};
  if (!Node.takesEnds(config, port)) return {};
  const look = config.ends ?? ends;
  const faced = Node.definitionOf(config.spec)?.flangeFaced === true;
  return { fitting: look === "flanged" && faced ? "mate" : look };
};

const endOf = (
  handle: schematic.Edge["source"],
  draw: Edge.Draw,
  params: CreateParams,
): Edge.Lines.End | null => {
  const internals = params.nodes.get(handle.node)?.internals;
  if (internals == null) return null;
  const endpoint = Diagram.resolveEndpoint(internals, handle.param);
  if (endpoint == null) return null;
  return {
    node: handle.node,
    handle: endpoint,
    ...fittingOf(handle, internals.positionAbsolute, draw, params),
  };
};

const lookOf = ({
  variant,
  strokeWidth,
  strokeColor,
}: Edge.Config): Pick<
  Edge.Lines.Pipe,
  "draw" | "wire" | "strokeWidth" | "color" | "width"
> => {
  const { draw, wire } = Edge.resolveSpec(variant);
  const width = Edge.Lines.widthOf(draw, strokeWidth);
  return { draw, wire, strokeWidth, color: strokeColor, width };
};

/** draftOf returns the line that a person draws, which looks like the pipe it becomes,
 * and adds the bodies at its ends to bodies. */
const draftOf = (
  { configs, edges, lines }: CreateParams,
  bodies: Scene["bodies"],
): Edge.Lines.Pipe[] => {
  const draft = lines.draft();
  if (draft == null) return [];
  const { source, bends } = draft;
  // A branch leaves its pipe from a point that no symbol holds.
  if (!bodies.has(source.node))
    bodies.set(source.node, pointBody(source.node, source.handle.position, "around"));
  let target = draft.target;
  if (target == null) {
    const free = bends.at(-1);
    if (free == null) return [];
    bodies.set(DRAFT_TARGET, pointBody(DRAFT_TARGET, free, "free"));
    target = { node: DRAFT_TARGET, handle: { position: free, orientation: "left" } };
  }
  const kin = draft.replaces ?? draft.branches;
  let config = edges.find(({ key }) => key === kin)?.config;
  if (config == null) {
    config = Edge.REGISTRY.pipe.defaultConfig();
    config.strokeColor = inheritedColor(configs.get(source.node)) ?? config.strokeColor;
  }
  return [
    {
      key: Edge.Lines.DRAFT,
      source,
      target,
      bends,
      segments: [],
      unfinished: true,
      ...lookOf(config),
    },
  ];
};

/** create reads the scene of a schematic. */
export const create = (params: CreateParams): Scene => {
  const { nodes, edges, configs, resolveText, lines } = params;
  const draft = lines.draft();
  const bodies: Scene["bodies"] = new Map();
  for (const node of nodes.values()) {
    const config = configs.get(node.id) as Node.Config | undefined;
    if (config != null) bodies.set(node.id, bodyOf(node, config, params));
  }
  const pipes = edges.flatMap((edge): Edge.Lines.Pipe[] => {
    const { key, config } = edge;
    const look = lookOf(config);
    const source = endOf(edge.source, look.draw, params);
    const target = endOf(edge.target, look.draw, params);
    if (source == null || target == null) return [];
    const { textStyle, textColor, positions } = config.label;
    const text = Node.Label.drawnText(config.label, edge.name).trim();
    return [
      {
        key,
        source,
        target,
        bends: lines.dragged(key) ?? config.bends,
        replaced: key === draft?.replaces,
        segments: config.segments,
        rank: edge.zIndex,
        label:
          text === ""
            ? undefined
            : {
                text,
                look: resolveText(textStyle, textColor),
                positions: lines.slid(key) ?? positions,
              },
        ...look,
      },
    ];
  });
  pipes.push(...draftOf(params, bodies));
  return { bodies, pipes, join: draft?.join };
};
