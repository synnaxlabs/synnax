// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, type rack, status, task } from "@synnaxlabs/client";
import { Theming } from "@synnaxlabs/lyra/theming";
import { array, deep, type record, verbs, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { Node } from "@/arc/graph/node";
import { Scope } from "@/arc/scope";
import { Flux } from "@/flux";
import { flux } from "@/flux/aether";
import { Task } from "@/task";
import type { Diagram } from "@/vis/diagram";

const RESOURCE_NAME = "Arc";
const PLURAL_RESOURCE_NAME = "Arcs";

const {
  useDispatch,
  useUndo: useUndoBase,
  useRedo: useRedoBase,
  useSingleDispatch: useSingleDispatchBase,
} = Flux.createDispatch<arc.Key, arc.Arc, arc.Action>({
  domain: (client) => client.arcs,
});

export { useDispatch };
export const useUndo = Scope.bindHook(useUndoBase);
export const useRedo = Scope.bindHook(useRedoBase);
export const useSingleDispatch = Scope.bindHook(useSingleDispatchBase);

export interface KeyParams {
  key: arc.Key;
}

export type RetrieveQuery = {
  key: arc.Key;
};

export const {
  use,
  useEnsure,
  useTombstone,
  useResult,
  createSelector,
  createResultSelector,
} = Flux.createRetrieve<RetrieveQuery, arc.Arc>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.arcs.retrieve(query),
  onChange: ({ client, query: { key } }, handler) =>
    client.arcs.watch({ key }).onChange(handler),
  getCached: ({ client, query: { key } }) => client.arcs.watch({ key }).getCached(),
  awaitCreation: true,
});

export const useResultType = createResultSelector(({ type }) => type);

export type RetrieveMultipleQuery = {
  keys: arc.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  arc.Arc[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) => await client.arcs.retrieve(keys),
  onChange: ({ client, query: { keys } }, handler) =>
    client.arcs.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.arcs.watch(keys).getCached(),
});

export const { useResult: useResultList } = Flux.createRetrieve<
  arc.RetrieveMultipleParams,
  arc.Arc[]
>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client, query }) => client.arcs.watch(query)),
});

// graphOf returns the graph of a graph-mode Arc. Only the graph editor reads it, and it
// renders only for a graph-mode Arc.
const graphOf = (a: arc.Arc): arc.graph.Graph => {
  if (a.source.mode !== "graph") throw new Error(`${a.name} is not a graph-mode Arc`);
  return a.source.graph;
};

// useAllNodes returns every graph node of the Arc with the given key as diagram
// nodes. graph.Node is a structural superset of Diagram.Node, so the cached array
// is returned by reference with no translation, keeping selections referentially
// stable across unrelated cache updates.
export const useAllNodes = Scope.bindHook(
  createSelector<Diagram.Node[]>((a) => graphOf(a).nodes),
);

export interface NodesParams extends KeyParams {
  keys: string[];
}

// useNodes returns only the graph nodes whose keys are in the given set. The
// result is compared by value, so a consumer that tracks a selection re-renders only
// when its nodes change, not on every node mutation.
export const useNodes = Scope.bindHook(
  createSelector<Diagram.Node[], NodesParams>(
    (a, { keys }) => {
      if (keys.length === 0) return [];
      const keySet = new Set(keys);
      return graphOf(a).nodes.filter((n) => keySet.has(n.key));
    },
    (a, b) => array.equal(a, b),
  ),
);

// useAllEdges returns every graph edge of the Arc with the given key as diagram
// edges. graph.Edge is a structural superset of Diagram.Edge, so the cached array
// is returned by reference with no translation, keeping selections referentially
// stable across unrelated cache updates.
export const useAllEdges = Scope.bindHook(
  createSelector<Diagram.Edge[]>((a) => graphOf(a).edges),
);

export interface NodePropsParams extends KeyParams {
  nodeKey: string;
}

// useNodeConfig returns the typed config for a single graph node. Returned by
// reference, so the selection only re-runs when that node's config changes.
export const useNodeConfig = Scope.bindHook(
  createSelector<Node.Config, NodePropsParams>(
    (a, { nodeKey }) => graphOf(a).inputs[nodeKey] as Node.Config,
  ),
);

const useDocumentNodeForm = Flux.createDocumentForm<
  arc.Key,
  arc.Arc,
  typeof Node.configZ,
  NodePropsParams
>({
  name: "Arc node",
  schema: Node.configZ,
  domain: (client) => client.arcs,
  useEnsure,
  toValues: (a, { nodeKey }) => graphOf(a).inputs[nodeKey] as Node.Config,
  pathOf: ({ nodeKey }) => ["graph", "inputs", nodeKey],
});

const useNodeFormBase = (query: NodePropsParams) => useDocumentNodeForm({ query });

/** A form over one node's inputs in the cached Arc graph. */
export const useNodeForm = Scope.bindHook(useNodeFormBase);

// useMode returns the representation mode of the Arc with the given key. It
// requires the arc to be cached, so callers must render it beneath an Arc.Suspended
// boundary that has retrieved the arc.
export const useMode = Scope.bindHook(createSelector(({ source }) => source.mode));

// useHasText reports whether the Arc with the given key has a cached document.
// It returns a stable boolean, so an editor that drives its document imperatively
// re-renders only when the document first becomes available, not on every edit.
export const useHasText = Scope.bindHook(
  createSelector(({ source }) => source.mode === "text" && source.text.doc != null),
);

export const useName = Scope.bindHook(createSelector(({ name }) => name));

export const useType = Scope.bindHook(createSelector(({ type }) => type));

export const useDirectory = Scope.bindHook(
  createSelector(({ directory }) => directory),
);

export interface AddNodeProps {
  key: string;
  type: string;
  position?: xy.Crude;
}

// useAddNode returns a callback that appends a node of the given function type at
// the given position, seeding its config from the type's default props. The Arc key
// is resolved from the surrounding scope unless overridden.
export const useAddNode = (keyOverride?: arc.Key) => {
  const key = Scope.use(keyOverride);
  const theme = Theming.use();
  const { dispatch } = useDispatch();
  return ({ key: nodeKey, type, position }: AddNodeProps) => {
    const spec = (Node.REGISTRY as Record<string, Node.Spec>)[type];
    if (spec == null) return;
    dispatch({
      key,
      actions: [
        arc.setNode({
          node: { key: nodeKey, position: xy.construct(position ?? xy.ZERO) },
        }),
        arc.setNodeInputs({
          key: nodeKey,
          inputs: spec.defaultConfig(theme) as record.Unknown,
        }),
      ],
    });
  };
};

export const { useUpdate: useDelete } = Flux.createUpdate<arc.Key | arc.Key[]>({
  name: PLURAL_RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.arcs.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export const formSchema = z
  .object({
    key: arc.keyZ.optional(),
    name: z.string().min(1, "Name is required"),
    mode: arc.modeZ,
    type: arc.typeZ,
  })
  .superRefine(({ name, type }, ctx) => {
    if (type !== "module" || name === "") return;
    const res = arc.identifierZ.safeParse(name);
    if (!res.success)
      ctx.addIssue({
        code: "custom",
        path: ["name"],
        message: res.error.issues[0].message,
      });
  });

export const formPath = deep.path<z.infer<typeof formSchema>>();

export const ZERO_FORM_VALUES: z.infer<typeof formSchema> = {
  name: "",
  mode: "text",
  type: "automation",
};

export type FormQuery = Record<string, never>;

export const useForm = Flux.createForm<FormQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  update: async ({ client, value, set }) => {
    const { mode, ...rest } = value();
    const res = await client.arcs.create({ ...rest, source: { mode } });
    set(formPath.key, res.key);
  },
});

export type CreateParams = arc.New;

export const { useUpdate: useCreate } = Flux.createUpdate<CreateParams, arc.Arc>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data, onOptimisticComplete }) =>
    await client.arcs.create(data, {
      onOptimistic: async ([optimistic]) => await onOptimisticComplete(optimistic),
    }),
});

export interface RenameParams extends Pick<arc.Arc, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.arcs.rename(key, name);
    return data;
  },
});

export interface UpdateTaskParams extends arc.UpdateTaskParams {
  key: arc.Key;
}

export const { useUpdate: useUpdateTask } = Flux.createUpdate<
  UpdateTaskParams,
  task.Task | null
>({
  name: `${RESOURCE_NAME} task`,
  verbs: verbs.SET,
  update: async ({ client, data: { key, ...params } }) =>
    await client.arcs.updateTask(key, params),
});

export type RetrieveTaskParams = {
  arcKey: arc.Key;
};

export const {
  useResult: useResultTask,
  createResultSelector: createTaskResultSelector,
} = Flux.createRetrieve<RetrieveTaskParams, task.Task | null>({
  name: "task",
  retrieve: async ({ client, query }) => await client.arcs.task.retrieve(query.arcKey),
  onChange: ({ client, query }, handler) =>
    client.arcs.task.watch(query.arcKey).onChange(handler),
  getCached: ({ client, query }) => client.arcs.task.watch(query.arcKey).getCached(),
});

const useDriftedResult = createTaskResultSelector(
  (tsk) => tsk != null && task.drifted(tsk),
);

/**
 * Whether the arc's running instance was deployed from different content, config, or
 * rack than its task now holds. The Core rewrites the task config whenever the arc's
 * compiled program changes, including by an edit to a module it imports, so content
 * drift surfaces as ordinary task config drift. Arcs that are not running never drift.
 * Re-renders only when the boolean changes.
 */
export const useDrifted = (query: RetrieveTaskParams): boolean =>
  useDriftedResult(query).data === true;

export interface UseTaskControlsReturn {
  running: boolean;
  taskKey: task.Key;
  taskRack: rack.Key;
  /** The performance level of the task, or auto when the arc has no task. */
  taskPerformance: arc.task.Performance;
  /** Whether the task starts when its Driver starts. False when the arc has no task. */
  taskAutoStart: boolean;
  /** Starts the task. The driver rebuilds from the current config when it drifted. */
  onStart: () => void;
  /** Stops the running instance. */
  onStop: () => void;
  onStartStop: () => void;
  taskStatus: status.Status;
}

const { useResult: useResultModuleStatus } = Flux.createRetrieve<
  RetrieveQuery,
  status.Status | null
>({
  name: "Arc status",
  retrieve: async ({ client, query }) => await client.arcs.status.retrieve(query.key),
  onChange: ({ client, query }, handler) =>
    client.arcs.status.watch(query.key).onChange(handler),
  getCached: ({ client, query }) => client.arcs.status.watch(query.key).getCached(),
});

/**
 * The stored compile status of the module with the given key, or the read status
 * until it loads.
 */
export const useModuleStatus = (key: arc.Key): status.Status => {
  const { data, variant, status: readStatus } = useResultModuleStatus({ key });
  return variant !== "success" || data == null ? readStatus : data;
};

export type RetrieveChangesQuery = {
  key: arc.Key;
  /** The task's config hash. The Core rewrites the changes with the task, so a new
   * hash is what asks again. */
  configHash: string;
};

const { useResult: useResultChanges } = Flux.createRetrieve<
  RetrieveChangesQuery,
  arc.Change[]
>({
  name: "Arc changes",
  retrieve: async ({ client, query }) => await client.arcs.retrieveChanges(query.key),
});

/**
 * What changed in the automation since its task was deployed, as the Core last saw
 * it. Empty until it loads.
 */
export const useChanges = (query: RetrieveChangesQuery): arc.Change[] =>
  useResultChanges(query).data ?? [];

const notDeployed = (name: string) =>
  status.create({ name, variant: "disabled", message: "Task not deployed" });

/**
 * Running state and start/stop controls for the arc's task. The params hook into the
 * commands the controls send.
 */
export const useTaskControls = (
  key: arc.Key,
  name: string,
  params?: Flux.UseDirectUpdateParams<Task.CommandParams>,
): UseTaskControlsReturn => {
  const { data: tsk, variant, status: readStatus } = useResultTask({ arcKey: key });
  const cmd = Task.useCommand(params);
  const isRunning = tsk?.status?.details.running ?? false;
  const taskKey = tsk?.key ?? "";
  const taskRack = tsk?.rack ?? 0;
  const taskPerformance =
    tsk == null ? "auto" : arc.task.performanceZ.parse(tsk.config.performance);
  const taskAutoStart = tsk?.config.autoStart === true;
  const exec = (type: "start" | "stop") => {
    if (taskKey === "") return;
    cmd.update([{ task: taskKey, type }]);
  };
  const onStart = () => exec("start");
  const onStop = () => exec("stop");
  const onStartStop = () => (isRunning ? onStop() : onStart());
  return {
    running: isRunning,
    taskKey,
    taskRack,
    taskPerformance,
    taskAutoStart,
    onStart,
    onStop,
    onStartStop,
    taskStatus: variant !== "success" ? readStatus : (tsk?.status ?? notDeployed(name)),
  };
};
