// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, type rack, status, task } from "@synnaxlabs/client";
import { deep, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { describeFailure } from "@/arc/describeFailure";
import { Scope } from "@/arc/scope";
import { Channel } from "@/channel";
import { Flux } from "@/flux";
import { flux } from "@/flux/aether";
import { Task } from "@/task";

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

/** Whether the Arc in scope ignores the unit of a channel. */
export const useIgnoresUnits = Scope.bindHook(createSelector(arc.ignoresUnits));

export const useUnits = Scope.bindHook(createSelector(({ units }) => units));

export const useFolder = Scope.bindHook(createSelector(({ folder }) => folder));

export const { useUpdate: useDelete } = Flux.createUpdate<arc.Key | arc.Key[]>({
  name: PLURAL_RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await describeFailure(() =>
      client.arcs.delete(data, {
        onOptimistic: async () => await onOptimisticComplete(data),
      }),
    );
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
    const res = await describeFailure(() =>
      client.arcs.create({ ...rest, source: { mode } }),
    );
    set(formPath.key, res.key);
  },
});

export type CreateParams = arc.New;

export const { useUpdate: useCreate } = Flux.createUpdate<CreateParams, arc.Arc>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data, onOptimisticComplete }) =>
    await describeFailure(() =>
      client.arcs.create(data, {
        onOptimistic: async ([optimistic]) => await onOptimisticComplete(optimistic),
      }),
    ),
});

export interface RenameParams extends Pick<arc.Arc, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await describeFailure(() => client.arcs.rename(key, name));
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

/** An Arc that starts to use the units of its channels, or an edit of a channel. */
export type AffectedProgramsQuery = { arc: arc.Key } | { channel: Channel.EditParams };

/** The programs that a change affects. Reads nothing while the query is null. */
export const {
  useResult: useResultAffectedPrograms,
  /** Discards an answer, so that the next read of its query asks the Core again. */
  useInvalidate: useInvalidateAffectedPrograms,
} = Flux.createRetrieve<AffectedProgramsQuery, arc.AffectedPrograms>({
  name: "Affected programs",
  retrieve: async ({ client, query }) =>
    await client.arcs.retrieveAffectedPrograms(
      "arc" in query
        ? query
        : { channel: query.channel.key, actions: Channel.editActions(query.channel) },
    ),
});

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
