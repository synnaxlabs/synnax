// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { caseconv, deep, patch, record } from "@synnaxlabs/x";
import type { Draft } from "immer";

import { actions } from "@/actions";
import {
  type Action,
  addEdge,
  createReduceAll,
  type HandlerResult,
  type Handlers,
  removeEdge,
  removeNode,
  set,
  setNode,
  setNodePosition,
} from "@/schematic/actions.gen";
import { type ElementConfig, type ElementField, fieldOf } from "@/schematic/element";
import {
  type Edge,
  edgeConfigZ,
  nodeConfigZ,
  type Schematic,
  schematicZ,
} from "@/schematic/types.gen";

const isElementField = (field: string | undefined): field is ElementField =>
  field === "nodes" || field === "edges";

const CONFIG_FIELD = "config";

const PARENT_FIELD = "parent";

// The fields of a node or an edge that a path may name besides its config.
const OWN_FIELDS: Record<ElementField, readonly string[]> = {
  nodes: [PARENT_FIELD, "locked", "name", "zIndex"],
  edges: ["name", "zIndex"],
};

const hasNode = (state: Draft<Schematic>, key: string): boolean =>
  record.indexOfKey(state.nodes, key) !== -1;

const hasEdge = (state: Draft<Schematic>, key: string): boolean =>
  record.indexOfKey(state.edges, key) !== -1;

// A path into a node or edge goes into its config, or names one of its own fields. An
// action on a node or edge that does not exist does nothing.
const applyPath = (state: Draft<Schematic>, action: patch.Action): HandlerResult => {
  const path = patch.pathOf(action);
  const [list, key] = path;
  if (!isElementField(list)) return actions.applyPath(state, action, schematicZ);
  const own = OWN_FIELDS[list];
  // The path holds the form the Core stores, and OWN_FIELDS the form of the cache.
  const [, , field] = caseconv.snakeToCamelPath(path.slice(0, 3), {
    schema: schematicZ,
  }).path;
  if (field != null && (field === CONFIG_FIELD || own.includes(field)))
    return actions.applyEntryPath(state, action, [list], schematicZ);
  if (key != null && path.length > 2 && record.indexOfKey(state[list], key) === -1)
    return actions.NO_OP_RESULT;
  throw new Error(
    `[Schematic] - a path into ${list} must go into the config of one entry or ` +
      `name one of ${own.join(", ")}`,
  );
};

const isConfigEdit = (action: Action): boolean => {
  switch (action.type) {
    case "set":
    case "remove":
      return isElementField(patch.pathOf(action)[0]);
    default:
      return false;
  }
};

const handlers: Handlers = {
  create: (state, payload) => {
    Object.assign(state, payload.schematic);
    return { inverse: [], targets: [payload.schematic.key] };
  },

  setNodePosition: (state, payload) => {
    const node = state.nodes[record.indexOfKey(state.nodes, payload.key)];
    if (node == null) return actions.NO_OP_RESULT;
    const oldPosition = { x: node.position.x, y: node.position.y };
    node.position = payload.position;
    return {
      inverse: [setNodePosition({ key: payload.key, position: oldPosition })],
      targets: [payload.key],
    };
  },
  setNode: (state, payload) => {
    const idx = record.indexOfKey(state.nodes, payload.node.key);
    const node = state.nodes[idx];
    if (node == null) {
      state.nodes.push(payload.node);
      return {
        inverse: [removeNode({ key: payload.node.key })],
        targets: [payload.node.key],
      };
    }
    const oldNode = actions.snapshotDraft(node);
    state.nodes[idx] = payload.node;
    return { inverse: [setNode({ node: oldNode })], targets: [payload.node.key] };
  },
  removeNode: (state, payload) => {
    const idx = record.indexOfKey(state.nodes, payload.key);
    const node = state.nodes[idx];
    if (node == null) return actions.NO_OP_RESULT;
    const oldNode = actions.snapshotDraft(node);
    state.nodes.splice(idx, 1);
    const inverse: Action[] = [setNode({ node: oldNode })];
    const targets = [payload.key];
    const touches = (e: Edge): boolean =>
      e.source.node === payload.key || e.target.node === payload.key;
    const connected = state.edges.filter(touches);
    for (const e of connected) {
      inverse.push(addEdge({ edge: actions.snapshotDraft(e) }));
      targets.push(e.key);
    }
    state.edges = state.edges.filter((e) => !touches(e));
    const { parent } = oldNode;
    for (const n of state.nodes) {
      if (n.parent !== payload.key) continue;
      inverse.push(set({ path: ["nodes", n.key, PARENT_FIELD], value: payload.key }));
      if (parent == null) delete n.parent;
      else n.parent = parent;
      targets.push(n.key);
    }
    return { inverse, targets };
  },
  addEdge: (state, payload) => {
    const { key, source, target } = payload.edge;
    if (
      hasEdge(state, key) ||
      !hasNode(state, source.node) ||
      !hasNode(state, target.node)
    )
      return actions.NO_OP_RESULT;
    state.edges.push(payload.edge);
    return {
      inverse: [removeEdge({ key: payload.edge.key })],
      targets: [payload.edge.key],
    };
  },

  removeEdge: (state, payload) => {
    const idx = record.indexOfKey(state.edges, payload.key);
    const edge = state.edges[idx];
    if (edge == null) return actions.NO_OP_RESULT;
    const oldEdge = actions.snapshotDraft(edge);
    state.edges.splice(idx, 1);
    return { inverse: [addEdge({ edge: oldEdge })], targets: [payload.key] };
  },
  ...actions.createPathHandlers(applyPath),
};

export const reduceAll = createReduceAll(handlers);

export interface SetChangedArgs {
  /** The key of the node or edge. */
  key: string;
  base: ElementConfig;
  next: ElementConfig;
}

/**
 * Writes only the fields of the config of a node or edge that differ between base and
 * next, so a concurrent edit to another field of the element survives.
 * @returns the actions to dispatch, with none when nothing differs.
 */
export const setChanged = ({ key, base, next }: SetChangedArgs): Action[] => {
  const field = fieldOf(base);
  const schema = field === "edges" ? edgeConfigZ : nodeConfigZ;
  return patch
    .diff(schema, base, next)
    .map((a) => patch.prefix(a, [field, key, CONFIG_FIELD]));
};

/**
 * Converts a path action from the camelCase form of the cached schematic into the
 * snake_case form that the Core stores. Other actions keep their form.
 */
export const encode = (state: Schematic, action: Action): Action => {
  switch (action.type) {
    case "set":
    case "remove":
    case "insert":
    case "move":
      return patch.camelToSnake(action, { schema: schematicZ, data: state });
    default:
      return action;
  }
};

const partOf = (action: Action): string | undefined => {
  if (action.type === "set_node_position") return action.setNodePosition.key;
  if (!actions.isPathAction(action)) return undefined;
  return patch.pathOf(action).slice(0, 2).join(".");
};

const replaces = (next: Action, action: Action): boolean => {
  if (action.type === "set_node_position") return next.type === action.type;
  if (action.type !== "set" || next.type !== "set") return false;
  const { path, guards } = action.set;
  return deep.equal(next.set.path, path) && deep.equal(next.set.guards, guards);
};

/**
 * Drops each move of a node that a later one replaces, and each set of a field that the
 * next edit of its node or edge sets again.
 */
export const compact = (list: Action[]): Action[] =>
  actions.compact(list, partOf, replaces);

export const createOf = (action: Action) =>
  action.type === "create" ? action.create.schematic : undefined;

export const kindOf = (actions: Action[]): string => {
  const [first] = actions;
  if (first == null) return "default";
  // A drag dispatches a stream of `set_node_position` per frame, plus the config edits
  // that augmentWithEdgePaths makes for the edges it moves. Both shapes are part of one
  // user gesture and must coalesce together; classify them all as "move" so the
  // per-kind coalesce window collapses them into a single undoable.
  const hasMove = actions.some((a) => a.type === "set_node_position");
  const onlyMoveOrSegment = actions.every(
    (a) => a.type === "set_node_position" || isConfigEdit(a),
  );
  if (hasMove && onlyMoveOrSegment) return "move";
  // One gesture changes a varying number of fields, such as a resize that changes the
  // width on one frame and both sides on the next.
  if (actions.every(isConfigEdit)) return "config";
  if (actions.length === 1) return first.type;
  return "transaction";
};
