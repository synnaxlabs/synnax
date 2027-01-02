// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, type project, schematic } from "@synnaxlabs/client";
import { array, deep, map, verbs } from "@synnaxlabs/x";

import { Flux } from "@/flux";
import { Assembly } from "@/schematic/assembly";
import { type ElementConfig, elementConfigZ } from "@/schematic/element";
import { Group } from "@/schematic/group";
import { Layers } from "@/schematic/layers";
import { drawnOf } from "@/schematic/measure";
import { Node } from "@/schematic/node";
import { createPreprocess } from "@/schematic/preprocess";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";

const RESOURCE_NAME = "schematic";
const PLURAL_RESOURCE_NAME = "schematics";

export type RetrieveQuery = schematic.RetrieveSingleParams;

// Prefers the cached copy: it may hold locally replayed edits ahead of the server.
export const {
  use,
  useEnsure,
  useTombstone,
  useRead: useReadBase,
  createSelector,
} = Flux.createRetrieve<RetrieveQuery, schematic.Schematic>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.schematics.retrieve(query.key),
  onChange: ({ client, query }, handler) =>
    client.schematics.watch(query.key).onChange(handler),
  getCached: ({ client, query }) => client.schematics.watch(query.key).getCached(),
  awaitCreation: true,
});

export type RetrieveMultipleQuery = {
  keys: schematic.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  schematic.Schematic[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) =>
    await client.schematics.retrieve(keys),
  onChange: ({ client, query: { keys } }, handler) =>
    client.schematics.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.schematics.watch(keys).getCached(),
});

export interface KeyParams {
  key: schematic.Key;
}

export const useAllNodes = Scope.bindHook(createSelector(({ nodes }) => nodes));

/** @returns the project of the schematic, if it has one. */
export const useProject = Scope.bindHook(createSelector(({ project }) => project));

export const useAllEdges = Scope.bindHook(createSelector(({ edges }) => edges));

// Entry equality keeps the record's reference stable across edits that change no
// config, such as a drag.
const configsEqual = (
  a: Record<string, ElementConfig>,
  b: Record<string, ElementConfig>,
): boolean => {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every((k) => a[k] === b[k]);
};

export const useAllConfigs = Scope.bindHook(
  createSelector((s, _, client) => client.schematics.configsOf(s), configsEqual),
);

// Value equality keeps the map's reference stable across unrelated config edits,
// so consumers memoizing on it re-run only when group membership changes.
export const useParentOf = Scope.bindHook(
  createSelector(({ nodes }) => Group.buildParentOf(nodes), map.equal),
);

export const useAccessoryHosts = createSelector<Node.Accessories.Hosts>(({ nodes }) => {
  const assemblies = new Set<string>();
  const tanks = new Map<string, string>();
  const coils = new Map<string, string>();
  const jackets = new Set<string>();
  for (const node of nodes) {
    if (Node.GroupBox.isAssembly(node.config)) assemblies.add(node.key);
    if (node.parent == null) continue;
    if (Assembly.isHost(node)) tanks.set(node.parent, node.key);
    const kind = Assembly.kindOf(node);
    if (kind === "coil") coils.set(node.key, node.parent);
    if (kind === "jacket") jackets.add(node.parent);
  }

  const coiled = new Set<string>();
  const jacketed = new Set<string>();
  const fitted = new Set<string>();
  const tankIn = (parent: string): string | undefined =>
    assemblies.has(parent) ? tanks.get(parent) : undefined;
  for (const [key, parent] of coils) {
    const tank = tankIn(parent);
    if (tank == null) continue;
    coiled.add(tank);
    fitted.add(key);
  }
  for (const parent of jackets) {
    const tank = tankIn(parent);
    if (tank != null) jacketed.add(tank);
  }
  return { coiled, jacketed, fitted };
}, deep.equal);

// Value equality keeps the set's reference stable across edits that lock nothing.
export const useLocked = Scope.bindHook(
  createSelector<ReadonlySet<string>>(({ nodes }) => Group.lockedOf(nodes), deep.equal),
);

/** useSeen returns, for each group that fits its parts, whether it draws something of
 * its own. */
export const useSeen = Scope.bindHook(
  createSelector(({ nodes }) => Group.seenOf(nodes), map.equal),
);

/** usePinned returns the keys of the pinned items. See {@link Group.pinnedOf}. */
export const usePinned = Scope.bindHook(
  createSelector<ReadonlySet<string>>(
    ({ nodes, edges }) => Group.pinnedOf(nodes, edges),
    deep.equal,
  ),
);

/**
 * useLayers returns the layers of the schematic: its tree and items. Value equality
 * keeps the reference stable across edits that change no layer, such as a drag.
 */
export const useLayers = Scope.bindHook(
  createSelector<Layers.Tree>((s) => Layers.build(s), deep.equal),
);

export interface ConfigParams extends KeyParams {
  elKey: string;
}

const configOf = (
  { nodes, edges }: schematic.Schematic,
  elKey: string,
): ElementConfig | undefined =>
  (nodes.find((n) => n.key === elKey) ?? edges.find((e) => e.key === elKey))?.config;

export const useElementConfig = Scope.bindHook(
  createSelector<ElementConfig | undefined, ConfigParams>(
    (s, { elKey }, client) => client.schematics.configsOf(s)[elKey],
  ),
);

/** useElementName returns the name of a node or a line, empty when it has none. */
export const useElementName = Scope.bindHook(
  createSelector<string, ConfigParams>(
    (s, { elKey }, client) => client.schematics.namesOf(s).get(elKey) ?? "",
  ),
);

const useField = Scope.bindHook(
  createSelector<schematic.ElementField, ConfigParams>((s, { elKey }, client) => {
    const config = client.schematics.configsOf(s)[elKey];
    if (config == null) throw new NotFoundError(`Schematic element ${elKey} not found`);
    return schematic.fieldOf(config);
  }),
);

export interface KeysParams extends KeyParams {
  keys: string[];
}

export const useConfigs = Scope.bindHook(
  createSelector<Map<string, ElementConfig>, KeysParams>((s, { keys }, client) => {
    const configs = client.schematics.configsOf(s);
    const result = new Map<string, ElementConfig>();
    for (const elKey of keys) {
      const cfg = configs[elKey];
      if (cfg != null) result.set(elKey, cfg);
    }
    return result;
  }, map.equal),
);

/** useExistingKeys returns the keys that the schematic still holds, in their order. */
export const useExistingKeys = Scope.bindHook(
  createSelector<string[], KeysParams>((s, { keys }, client) => {
    const configs = client.schematics.configsOf(s);
    return keys.filter((elKey) => elKey in configs);
  }, array.equal),
);

/**
 * useWholeGroup returns the key of the one plain group that the keys select as a whole,
 * or null when they select anything else.
 */
export const useWholeGroup = Scope.bindHook(
  createSelector<string | null, KeysParams>((s, { keys }) => Group.wholeOf(keys, s)),
);

/** usePartCount returns how many parts of a group a layout places. */
export const usePartCount = Scope.bindHook(
  createSelector<number, ConfigParams>(
    ({ nodes }, { elKey }) =>
      nodes.filter((n) => n.parent === elKey && !Node.isJunction(n.config)).length,
  ),
);

export const useName = Scope.bindHook(createSelector(({ name }) => name));

/** useEnds returns how pipes join a symbol or tank that sets no ends of its own. */
export const useEnds = Scope.bindHook(createSelector(({ ends }) => ends));

export type DeleteParams = schematic.Key | schematic.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.schematics.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export interface UseCreateParams extends schematic.New {
  project: project.Key;
}

export const { useUpdate: useCreate } = Flux.createUpdate<
  UseCreateParams,
  schematic.Schematic
>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data, onOptimisticComplete }) =>
    await client.schematics.create(data, {
      renameIfTaken: true,
      onOptimistic: async ([optimistic]) => await onOptimisticComplete(optimistic),
    }),
});

/** preprocess rewrites a batch of actions before it applies, for a transaction, which
 * applies a batch as it is. A dispatch does so itself. */
export const preprocess = createPreprocess({ drawnOf });

export const {
  useDispatch,
  useUndo: useUndoBase,
  useRedo: useRedoBase,
  useSingleDispatch: useSingleDispatchBase,
} = Flux.createDispatch<schematic.Key, schematic.Schematic, schematic.Action>({
  domain: (client) => client.schematics,
  preprocess,
});

export const useSingleDispatch = Scope.bindHook(useSingleDispatchBase);

const { useSingleDispatch: useHeldDispatchBase } = Flux.createDispatch<
  schematic.Key,
  schematic.Schematic,
  schematic.Action
>({
  domain: (client) => client.schematics,
  preprocess: createPreprocess({ drawnOf, held: true }),
});

/**
 * useHeldDispatch returns a dispatch for the moves of a drag. In a group with a layout,
 * the nodes that it moves stay where the pointer holds them, and the others make room.
 */
export const useHeldDispatch = Scope.bindHook(useHeldDispatchBase);

/**
 * useInsert returns a dispatch for a batch that adds nodes. The places that the nodes
 * take in a group with a layout, once the canvas draws them, undo with the add in one
 * step.
 */
export const useInsert = (): ((actions: schematic.Action[]) => void) => {
  const key = Scope.use();
  const read = useRead();
  const { dispatch, beginTransaction } = useDispatch();
  return (actions) => {
    const tx = read() == null ? null : beginTransaction({ key });
    dispatch({ key, actions });
    void tx?.commit({ gathers: true });
  };
};

/**
 * useRead returns a function that reads the cached schematic when it is called, or
 * undefined while the schematic is not loaded. Its caller does not render again when
 * the schematic changes.
 */
export const useRead = Scope.bindHook(useReadBase);

/**
 * useReadConfig returns a function that reads the config of a node or a line in the
 * cached schematic when it is called. Its caller does not render again when the
 * schematic changes.
 */
export const useReadConfig = (): ((elKey: string) => ElementConfig | undefined) => {
  const client = Synnax.use();
  const read = useRead();
  return (elKey) => {
    const s = read();
    return s == null ? undefined : client?.schematics.configsOf(s)[elKey];
  };
};

/**
 * Edit builds the actions of an edit from the schematic as it is now, and dispatches
 * them as one undoable step. It returns whether the edit changed the schematic: not
 * while the schematic is not loaded, or when there are no actions.
 */
export type Edit = (build: (s: schematic.Schematic) => schematic.Action[]) => boolean;

/** useEdit returns the {@link Edit} of the schematic in scope. */
export const useEdit = (): Edit => {
  const read = useRead();
  const dispatch = useSingleDispatch();
  return (build) => {
    const s = read();
    const actions = s == null ? [] : build(s);
    if (actions.length === 0) return false;
    dispatch(actions);
    return true;
  };
};

export const useUndo = Scope.bindHook(useUndoBase);
export const useRedo = Scope.bindHook(useRedoBase);

interface FieldConfigParams extends ConfigParams {
  field: schematic.ElementField;
}

const useDocumentConfigForm = Flux.createDocumentForm<
  schematic.Key,
  schematic.Schematic,
  typeof elementConfigZ,
  FieldConfigParams,
  schematic.Action
>({
  name: "schematic element",
  schema: elementConfigZ,
  domain: (client) => client.schematics,
  useEnsure,
  toValues: (s, { elKey }) => configOf(s, elKey),
  pathOf: ({ field, elKey }) => [field, elKey, "config"],
  preprocess,
});

const useConfigFormBase = (query: ConfigParams) =>
  useDocumentConfigForm({ query: { ...query, field: useField(query) } });

/** A form over one element's config in the cached schematic. */
export const useConfigForm = Scope.bindHook(useConfigFormBase);

export interface RenameParams extends Pick<schematic.Schematic, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.schematics.rename(key, name);
    return data;
  },
});

/**
 * useGroup returns a callback that groups the given selection, dispatched as a
 * single undoable step. Returns the keys to select, the new group first, or null
 * when the selection cannot be grouped, as when a lock holds all of it.
 */
export const useGroup = (): ((selected: readonly string[]) => string[] | null) => {
  const read = useRead();
  const dispatch = useSingleDispatch();
  return (selected) => {
    const s = read();
    if (s == null) return null;
    const { nodes, edges } = s;
    const parentOf = Group.buildParentOf(nodes);
    const pinned = Group.pinnedOf(nodes, edges);
    if (Group.isLocked({ keys: selected, parentOf, lines: edges, pinned })) return null;
    const result = Group.createActions({ selected, nodes });
    if (result == null) return null;
    dispatch(result.actions);
    return result.selection;
  };
};

/**
 * useUngroup returns a callback that dissolves the groups the given selection
 * resolves to, dispatched as a single undoable step, but for those a lock holds.
 * Returns the freed member keys, or null when the selection touches no group.
 */
export const useUngroup = (): ((selected: readonly string[]) => string[] | null) => {
  const read = useRead();
  const dispatch = useSingleDispatch();
  return (selected) => {
    const s = read();
    if (s == null) return null;
    const pinned = Group.pinnedOf(s.nodes, s.edges);
    const free = selected.filter((k) => !pinned.has(k));
    const result = Group.ungroupActions(free, s.nodes);
    if (result == null) return null;
    dispatch(result.actions);
    return result.freed;
  };
};

/**
 * useMoveLayers returns a callback that drops symbols and groups at a place in the
 * layers, dispatched as a single undoable step. See {@link Layers.move}. Returns
 * whether the drop changed the schematic.
 */
export const useMoveLayers = (): ((
  params: Omit<Layers.MoveParams, "nodes">,
) => boolean) => {
  const edit = useEdit();
  return (params) => edit(({ nodes }) => Layers.move({ ...params, nodes }));
};
