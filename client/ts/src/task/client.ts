// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import {
  array,
  binary,
  caseconv,
  type CrudeTimeSpan,
  deep,
  type destructor,
  errors,
  filter,
  id,
  primitive,
  type record,
  strings,
  timer,
  TimeSpan,
  uuid,
  zod,
} from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import type { channel } from "@/channel";
import { DisconnectedError, NotFoundError, ValidationError } from "@/errors";
import type { framer } from "@/framer";
import type { group } from "@/group";
import type { project } from "@/project";
import { query } from "@/query";
import { rack } from "@/rack";
import { resource } from "@/resource";
import { status } from "@/status";
import { createOf, decodePath, encode, reduceAll } from "@/task/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/task/actions.gen";
import {
  isStarting,
  type MismatchFinder,
  type RackOf,
  type StartCall,
  StartHolds,
  type StatusOpener,
} from "@/task/hold";
import {
  changedTasks,
  type ChangeSourceOptions,
  changeSourceReq,
  changeSourceReqZ,
  type SourceChange,
  type SourceChanges,
  sourceChangesZ,
} from "@/task/source";
import {
  type ChannelSlot,
  type Command,
  commandZ,
  type Key,
  keyZ,
  type New,
  type Payload,
  type PayloadSchemas,
  payloadZ,
  resourceID,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  type StatusDetailsZodObject,
  statusZ,
  type Tare,
  type Where,
} from "@/task/types.gen";
import { LINES } from "@/task/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/task/where.gen";
import { util } from "@/util";

export type { PayloadSchemas as Schemas } from "@/task/types.gen";

export const COMMAND_CHANNEL_NAME = "sy_task_cmd";
export const ACTION_CHANNEL_NAME = "sy_task_action_set";
export const DELETE_CHANNEL_NAME = "sy_task_delete";

export interface DriftedParams extends Pick<
  Payload,
  "configHash" | "rack" | "status"
> {}

/** The fields that every config write sets. */
const CONFIG_FIELDS = ["config_hash"];

/**
 * Reports whether a task's live instance has drifted from its stored task: the task is
 * running and the stored config or rack differs from what the instance was deployed
 * with. Tasks that are not running never drift. Both hashes are server-assigned, so
 * this compares two given values and never hashes a config. A status with an empty
 * deployed hash never drifts: the deployed config is unknown, not different.
 * @returns True when a redeploy (start) would change the running instance.
 */
export const drifted = (task: DriftedParams): boolean => {
  const details = task.status?.details;
  if (details == null || !details.running || details.configHash === "") return false;
  return details.configHash !== task.configHash || details.rack !== task.rack;
};

// Temporary hack that filters the set of commands that should change the
// status of a task to loading.
// Issue: https://linear.app/synnax/issue/SY-2723/fix-handling-of-non-startstop-commands-loading-indicators-in-tasks
const LOADING_COMMANDS = ["start", "stop"];

// A rack is healthy while its Driver runs and reports no error.
const isRackHealthy = (stat: status.Status): boolean =>
  rack.statusDetailsZ.safeParse(status.detailsOf(stat)).data?.running === true &&
  stat.variant !== "error";

/** How long a command waits for the Driver before the wait is called off. */
const COMMAND_DEADLINE = TimeSpan.seconds(10);

/**
 * How long an acknowledged command waits for its next status. Each loading status
 * restarts the wait, so this limit ends only a wait whose command was lost, for example
 * to a Driver restart.
 */
const FINAL_STATUS_TIMEOUT = TimeSpan.minutes(2);

/**
 * How long to wait for the answer to a tare. The Driver gives one within 140 seconds:
 * two minutes for the channels to get values, then 20 seconds for the Core to store it.
 */
export const TARE_TIMEOUT = TimeSpan.seconds(150);

/** A command awaiting the Driver's reply. */
interface PendingCommand {
  cmd: Command;
  /** Gives up on the reply. Not set while the rack is down, when none can come. */
  timer?: NodeJS.Timeout;
  /** The status this client last wrote for the command, which is never its reply. */
  optimistic: Status;
  /** Whether the Driver said that it works on the command. */
  acknowledged: boolean;
  /** Whether the rack was down at any time since the command was sent. */
  wasDown: boolean;
  /** Whether the command is a stop that nothing answered, of a task that can run. */
  lost: boolean;
  /** Whether the write handlers got the warning since the rack was last down. */
  warned: boolean;
  /** The commands before this one, whose replies can still arrive after it. */
  earlier: Set<string>;
}

/** Says why a command got no answer, what the task does, and what to do now. */
const describeUnanswered = (
  { type }: Command,
  wasDown: boolean,
  running: boolean,
): string => {
  const cause = wasDown
    ? "The Driver was away from the Core and may not have got the command."
    : `The Driver did not respond within ${COMMAND_DEADLINE.toString()}.`;
  if (!running) return `${cause} Start the task again.`;
  const still = wasDown ? "The task still runs" : "The task may still run";
  return type === "stop"
    ? `${cause} ${still}. Stop it again.`
    : `${cause} ${still} its last deployed config. Start it again.`;
};

const isRunning = (stat: status.Status): boolean =>
  status.detailsOf(stat)?.running === true;

/**
 * The task status schema without a details-data schema. Hoisted because statusZ()
 * builds a fresh schema per call, which costs far more than the parse itself.
 */
export const defaultStatusZ = statusZ();

/** One command sent to a task, as issued from the task itself. */
export interface TaskExecuteCommandParams {
  type: string;
  args?: record.Unknown;
}

/** One command sent to a task, as issued from the client. */
export interface ExecuteCommandParams
  extends TaskExecuteCommandParams, Pick<NewCommand, "configHash" | "pinned"> {
  task: Key;
}

/** Several commands sent in one round trip. */
export interface ExecuteCommandsParams {
  commands: NewCommand[];
}

/** A command awaited to completion, as issued from the task itself. */
export interface TaskExecuteCommandSyncParams extends TaskExecuteCommandParams {
  /**
   * How long to wait for the Driver to acknowledge the command. It includes the time
   * that a start waits for a Driver that is starting. Once the Driver does, each
   * loading status restarts the wait for the next status, which lasts two minutes or
   * the timeout, whichever is longer.
   */
  timeout?: CrudeTimeSpan;
  /** Starts each wait for a status. Defaults to a timer on the system clock. */
  timer?: timer.Start;
}

export interface ExecuteCommandsSyncParams<StatusData extends z.ZodType> extends Pick<
  TaskExecuteCommandSyncParams,
  "timeout" | "timer"
> {
  commands: NewCommand[];
  statusDataZ: StatusData;
}

export interface ExecuteCommandSyncParams<StatusData extends z.ZodType>
  extends
    TaskExecuteCommandSyncParams,
    Pick<NewCommand, "task" | "configHash" | "pinned"> {
  statusDataZ: StatusData;
}

const throwIfFailed = (reply: status.Status<z.ZodType>): void => {
  if (reply.variant === "error") throw status.toError(reply);
};

/**
 * A unit of work a rack runs against hardware: its config, its running status, and the
 * commands it accepts. Get one from `client.tasks` rather than building it.
 */
export class Task<S extends PayloadSchemas = PayloadSchemas> {
  readonly key: Key;
  /** Names the task in files, links, and scripts. */
  readonly handle: string;
  readonly rack?: rack.Key;
  readonly project?: project.Key;
  name: string;
  internal: boolean;
  type: z.infer<S["type"]>;
  config: z.infer<S["config"]>;
  readonly configHash: string;
  /** The offset that the task subtracts from each channel that has one. */
  readonly tares: Tare[];
  status?: Status<S["statusData"]>;

  readonly schemas: S;
  private readonly frame?: framer.Client;
  private readonly sender?: CommandSender;

  get frameClient(): framer.Client {
    if (this.frame == null) throw new Error("Task not created");
    return this.frame;
  }

  constructor(
    {
      key,
      handle,
      rack,
      project,
      type,
      name,
      config,
      configHash = "",
      tares,
      internal = false,
      status,
    }: Payload<S>,
    schemas?: S,
    frameClient?: framer.Client,
    sender?: CommandSender,
  ) {
    this.key = key;
    this.handle = handle;
    this.rack = rack;
    this.project = project;
    this.name = name;
    this.type = type;
    this.config = config;
    this.configHash = configHash;
    this.tares = tares;
    this.schemas =
      schemas ??
      ({
        type: z.string(),
        config: z.unknown(),
        statusData: z.unknown().optional(),
      } as unknown as S);
    this.internal = internal;
    this.status = status;
    this.frame = frameClient;
    this.sender = sender;
  }

  get payload(): Payload<S> {
    return {
      key: this.key,
      handle: this.handle,
      rack: this.rack,
      project: this.project,
      name: this.name,
      type: this.type,
      config: this.config,
      configHash: this.configHash,
      tares: this.tares,
      status: this.status,
      internal: this.internal,
    };
  }

  get resourceID(): resource.ID {
    return resourceID(this.key);
  }

  /**
   * Sends a command. While the Driver that runs the task is starting, a start waits
   * for it, for at most five seconds from the call.
   * @returns the key of the command.
   * @throws {StartSupersededError} if a newer command for the task replaced a start
   * before it was sent.
   * @throws {Error} if the Driver of a start that waits did not start in time, or runs
   * on another minor version than the Core. The start is not sent then.
   */
  async executeCommand(params: TaskExecuteCommandParams): Promise<string> {
    const command = { ...params, task: this.key, configHash: this.configHash };
    const sender = this.sender ?? createSender(this.frameClient);
    return (await sender.send([command], () => this.rack))[0];
  }

  /**
   * Sends a command and waits for the reply of the task.
   * @throws once the timeout passes, or with the status of the rack once the Driver
   * that runs the task goes down, or once that Driver runs on another minor version
   * than the Core, or once the connection to the Core drops. When that Driver is
   * starting, a start waits for it as in {@link executeCommand}, and any
   * other command throws the status of the rack and is not sent.
   */
  async executeCommandSync(
    params: TaskExecuteCommandSyncParams,
  ): Promise<Status<S["statusData"]>> {
    const { timeout, timer, ...command } = params;
    const sender = this.sender ?? createSender(this.frameClient);
    const replies = await sender.sendSync<S["statusData"]>({
      commands: [{ ...command, task: this.key, configHash: this.configHash }],
      timeout,
      timer,
      name: this.name,
      rackOf: () => this.rack,
      statusDataZ: this.schemas.statusData,
    });
    return replies[0];
  }

  async start(): Promise<void> {
    await this.executeCommand({ type: "start" });
  }

  async stop(): Promise<void> {
    await this.executeCommand({ type: "stop" });
  }

  /**
   * Makes the present values of channels of a running read task read as zero, until a
   * clear, another tare, or a deploy that changes how the task gets the values.
   * @param channels - The channels to tare. Defaults to every float channel of the
   * task, so name an integer channel to tare it.
   * @throws {Error} if the Driver refuses the tare or does not answer in time.
   */
  async tare(channels: channel.Key[] = []): Promise<void> {
    throwIfFailed(
      await this.executeCommandSync({
        type: "tare",
        args: { keys: channels },
        timeout: TARE_TIMEOUT,
      }),
    );
  }

  /**
   * Removes the tares of channels of a read task, which does not have to run.
   * @param channels - The channels to clear. Defaults to every channel of the task.
   * @throws {Error} if the Driver refuses the clear or does not answer in time.
   */
  async clearTare(channels: channel.Key[] = []): Promise<void> {
    throwIfFailed(
      await this.executeCommandSync({
        type: "clear_tare",
        args: { keys: channels },
        timeout: TARE_TIMEOUT,
      }),
    );
  }

  async run<T>(fn: () => Promise<T>): Promise<T> {
    await this.start();
    try {
      return await fn();
    } finally {
      await this.stop();
    }
  }
}

/** Names one task in the cache: by key or by name. */
type SingleRequest = { key: Key } | { name: string };

const singleWhere = (q: SingleRequest): Where =>
  "key" in q ? { key: { eq: q.key } } : { name: { eq: q.name } };

const singleRetrieveParamsZ = z.union([
  z
    .strictObject({ key: keyZ, includeStatus: z.boolean().optional() })
    .transform(({ key, includeStatus }): RetrieveRequest => ({
      where: singleWhere({ key }),
      includeStatus,
    })),
  z
    .strictObject({ name: z.string(), includeStatus: z.boolean().optional() })
    .transform(({ name, includeStatus }): RetrieveRequest => ({
      where: singleWhere({ name }),
      includeStatus,
    })),
]);
/** Names one task: by key or by name. */
export type RetrieveSingleParams = z.input<typeof singleRetrieveParamsZ>;

/** Everything a multi-task retrieval can filter on. */
export type RetrieveMultipleParams = Omit<RetrieveRequest, "includeChannelSlots">;

// The cache holds stored tasks, and the Core computes the slots at each call.
const storedRequestZ = retrieveRequestZ.omit({ includeChannelSlots: true });
const filterParamsZ = retrieveInputZ(storedRequestZ.omit({ where: true }).shape);
type FilterParams = query.RequestInput<typeof filterParamsZ>;
const requestParamsZ = filter.requestInputZ(storedRequestZ, filterParamsZ);

const retrieveParamsZ = z.union([singleRetrieveParamsZ, requestParamsZ]);
/** Params for a task retrieval, single or multiple. */
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

// includeStatus does not change a query's identity: cached fetches always
// request it, so it is stripped before hashing.
const normalizeSingle = (params: RetrieveSingleParams): SingleRequest =>
  "key" in params ? { key: params.key } : { name: params.name };

const singleQueryZ = z
  .union([
    z.strictObject({ key: keyZ, includeStatus: z.boolean().optional() }),
    z.strictObject({ name: z.string(), includeStatus: z.boolean().optional() }),
    keyZ.transform((key) => ({ key })),
  ])
  .transform(normalizeSingle);

// includeStatus does not change a request's identity either: cached fetches
// always request it, so the schema strips it before hashing.
const retrieveMultiParamsZ = requestParamsZ.transform(
  ({ includeStatus: _, ...rest }) => rest,
);

type OneParams = query.OneInput<typeof retrieveMultiParamsZ>;

const isOneParams = (params: object): params is OneParams => query.addressesOne(params);

interface RetrieveSchemas<S extends PayloadSchemas = PayloadSchemas> {
  schemas?: S;
}

const retrieveResZ = <S extends PayloadSchemas = PayloadSchemas>(schemas?: S) =>
  retrieveResponseZ.extend({
    tasks: payloadZ(schemas)
      .array()
      .default(() => []),
  });

const createReqZ = <S extends PayloadSchemas = PayloadSchemas>(schemas?: S) =>
  z.object({
    tasks: payloadZ(schemas).array(),
    dispatchKey: z.string(),
    renameIfTaken: z.boolean().optional(),
  });
const createResZ = <S extends PayloadSchemas = PayloadSchemas>(schemas?: S) =>
  z.object({ tasks: payloadZ(schemas).array() });
const provisionNewReqZ = <S extends PayloadSchemas = PayloadSchemas>(schemas?: S) =>
  z.object({ task: payloadZ(schemas) });
const provisionReqZ = dispatchReqZ.omit({ dispatchKey: true }).extend({
  correctUnits: z.boolean().optional(),
  takeFrom: keyZ.array().optional(),
});
const provisionResZ = z.object({
  task: z.object({ key: keyZ }),
  stop: keyZ.array(),
  deploy: keyZ.array(),
});
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const matchesSingle = (t: Omit<Task, "status">, q: SingleRequest): boolean =>
  matches(LINES, t, singleWhere(q));

/** Config for {@link Client}. */
export interface ClientConfig {
  unary: UnaryClient;
  framer: framer.Client;
  cache: query.Cache;
  channels: query.Table<channel.Key, channel.Channel>;
  groups: query.Table<group.Key, group.Group>;
  statuses: status.Client;
  /** Finds the channel of each lookup, in order. Reads each path in the project. */
  lookUpChannels: (
    lookups: channel.Lookup[],
    project?: project.Lookup,
  ) => Promise<channel.Payload[]>;
  /** Aborts once the client closes, which drops each start that waits for a Driver. */
  closing?: AbortSignal;
  /** Finds a Driver on another minor than the Core. Without it, none is found. */
  findMismatch?: MismatchFinder;
  /** Receives the keys of tasks whose config changed on the Core. */
  onConfigChange?: (tasks: ReadonlySet<Key>) => void;
}

/**
 * @returns each text in the config, which holds the keys of the records that it names.
 * A number key is unique only within its type, so it is left out.
 */
const textsIn = (config: unknown): string[] => {
  if (typeof config === "string") return [config];
  if (typeof config !== "object" || config === null) return [];
  return Object.values(config).flatMap(textsIn);
};

interface Parsed {
  schema: z.ZodType;
  tasks: WeakMap<Task, Task | undefined>;
  deleted: WeakMap<query.Deleted<Task>, query.Deleted<Task>>;
}

/** The running tasks to stop and to deploy again. */
type Restarts = Pick<SourceChanges, "stop" | "deploy">;

/** How {@link Client.provision} deploys a task. */
export interface ProvisionOptions {
  /**
   * Whether the task states the right name of the unit that a channel has already. The
   * stored samples then have the new unit too, and no number changes. By default, only
   * new samples get the new unit.
   */
  correctUnits?: boolean;
  /**
   * The tasks that give up each channel that they write and that this task writes too.
   * The channel keeps its name and its data. A running one of them restarts, or stops
   * when it has no channels left. By default, no task gives up a channel, and both
   * write it. {@link arc.Client.retrieveAffectedPrograms} finds these tasks.
   */
  takeFrom?: Key[];
}

/**
 * The last answer of the Core about the channel slots of a task.
 * @internal
 */
export interface ChannelSlots {
  key: Key;
  /** The config that the answer is about. */
  config: unknown;
  /** The slots by path, with its segments joined as {@link deep.get} takes them. */
  slots: Record<string, ChannelSlot>;
}

/**
 * Creates, reads, deletes, and commands tasks on a Core. Reach it through
 * `client.tasks`. Reads are served from a cache a change stream keeps current.
 */
export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Omit<Task, "status">,
  Task,
  RetrieveSingleParams,
  SingleRequest
> {
  /** The task record table; injected into sibling clients at wiring. */
  readonly store: query.Table<Key, Omit<Task, "status">>;
  /**
   * The places in the config of a stored task that hold the key of a channel, or null
   * when the config does not name its device yet. Each slot carries the name of the
   * channel that a deploy makes for it, the data type of its channel after the next
   * deploy, and the data types that its channel can have. The path of a slot is the
   * path of the {@link set} that changes it. The Core computes the slots. An answer
   * stays until the next one that has slots, and a delete of the task drops it. An
   * answer follows the edits of a task that the client holds.
   * @internal
   */
  readonly channelSlots: query.Retrieves<Key, ChannelSlots | null>;
  private readonly slotAnswers: query.Table<Key, ChannelSlots>;
  private readonly cfg: ClientConfig;
  private readonly dispatcher: actions.Controller<Key, Omit<Task, "status">, Action>;
  private readonly pendingCommands = new Map<Key, PendingCommand>();
  private readonly holds: StartHolds;
  private readonly sender: CommandSender;
  private readonly parsed = new WeakMap<PayloadSchemas, Parsed>();
  // Each status that this client made for a command, with the status it stands over.
  private readonly localStatuses = new WeakMap<status.Status, status.Status | null>();

  constructor(cfg: ClientConfig) {
    const { cache, statuses } = cfg;
    const statusStore = statuses.store;
    const affectedKeys = (event: query.TableEvent<status.Key, status.Status>) =>
      statuses.ownerKeys(event, "task");
    const store = cache.createTable<Key, Omit<Task, "status">>({
      name: "tasks",
      equal: (a, b) => deep.equal(a.payload, b.payload),
      fetch: async (keys) => await this.fetchThrough(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // The slots show in forms of the tasks, so a failure names the tasks.
    const slotAnswers = cache.createTable<Key, ChannelSlots>({ name: store.name });
    store.subscribe((event) => {
      if (event.variant === "delete") slotAnswers.evict(event.key);
    });
    const encodeAll = actions.createEncodeAll(reduceAll, encode);
    // Every write to a task reaches the client as actions, the config hash included.
    const dispatcher = new actions.Controller<Key, Omit<Task, "status">, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(cfg.unary, "/task/dispatch", dispatchReqZ, dispatchResZ),
      reduce: (task, acts) => {
        const payload = task.payload;
        const { next, inverse, targets } = reduceAll(payload, acts);
        return { next: next === payload ? task : this.sugar(next), inverse, targets };
      },
      encode: (task, acts) => encodeAll(task.payload, acts),
      createOf: (action) => {
        const created = createOf(action);
        if (created == null) return undefined;
        // The status streams on its own channel and can land after the task, so the
        // status the create carries fills in until it does.
        const carried =
          action.type === "create" ? action.create.task.status : undefined;
        if (carried != null)
          statusStore.ingest(carried, { mode: "if-absent", changed: true });
        return this.sugar(created);
      },
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    const { onConfigChange } = cfg;
    if (onConfigChange != null)
      cache.listen({
        channel: ACTION_CHANNEL_NAME,
        records: store.name,
        schema: scopedActionZ,
        onChange: (changes) => {
          const changed = changes.filter(({ actions: acts }) =>
            acts.some((action) => actions.changesField(action, CONFIG_FIELDS)),
          );
          if (changed.length > 0)
            onConfigChange(new Set(changed.map(({ key }) => key)));
        },
      });
    cache.listen({
      channel: COMMAND_CHANNEL_NAME,
      records: store.name,
      schema: commandZ,
      onChange: (commands) =>
        statusStore.batch(() =>
          commands.forEach((changed) => {
            this.holds.onCommand(changed);
            if (!LOADING_COMMANDS.includes(changed.type)) return;
            // Commands reach every client, and only the status the cache holds for the
            // task has a known key, so a command for any other task shows nothing until
            // the Driver answers.
            const held = statuses.ownedBy(resourceID(changed.task));
            if (held == null) return;
            if (changed.type === "start" && this.isUnassigned(changed.task)) {
              this.refuseUnassigned(changed, held.key);
              return;
            }
            const optimistic = this.optimisticStatus(changed, held.key);
            this.setLocal(optimistic);
            this.awaitReply(changed, optimistic);
          }),
        ),
    });
    // A reply names its command in details.cmd. The Driver clears cmd on its next
    // status, so the reply is matched on arrival rather than when the deadline fires.
    statusStore.subscribe((event) => {
      if (event.variant !== "set") return;
      const { owner } = event.value;
      if (owner?.type === "rack") this.onRackStatus(event.value);
      if (owner?.type === "task") this.onTaskStatus(owner.key, event.value);
    });
    const composed = cache.derive<Key, Omit<Task, "status">, Task>({
      name: "tasks",
      source: store,
      compose: (record) => this.compose(record),
      equal: (a, b) => deep.equal(a.payload, b.payload),
      triggers: [query.deriveTrigger(statusStore, (event) => affectedKeys(event))],
    });
    statuses.holdOwned(store, resourceID);
    const single = cache.queries<SingleRequest, Task, Key, Task>({
      name: "task",
      table: composed,
      fetch: async (q) => [(await this.fetchSingle(q)).key],
      compose: (records) => records[0],
      keyOf: (q) => ("key" in q ? q.key : null),
      matches: matchesSingle,
      single: true,
    });
    super(cache, {
      name: "task",
      table: store,
      shortcut: shortcutZ,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.fetchThrough(req),
        matches: (t, req) => matches(LINES, t, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
        triggers: [
          query.trigger(statusStore, (event) => affectedKeys(event), {
            contentOnly: true,
          }),
        ],
      },
      compose: (record) => this.compose(record),
      single: { schema: singleQueryZ, space: single },
    });
    this.cfg = cfg;
    this.store = store;
    this.slotAnswers = slotAnswers;
    this.channelSlots = cache.queries<Key, ChannelSlots | null, Key, ChannelSlots>({
      name: "channel slots",
      table: slotAnswers,
      keyOf: (key) => key,
      fetch: async (key) => await this.fetchChannelSlots(key),
      compose: (records) => records[0] ?? null,
      triggers: [this.createSlotTrigger()],
    });
    this.dispatcher = dispatcher;
    this.holds = new StartHolds({
      openStatuses: this.openStatuses,
      retrieveOwned: this.retrieveOwned,
      findMismatch: cfg.findMismatch ?? (async () => undefined),
      show: (task) => this.showHeldStart(task),
      isLive: () => cache.live,
      closing: cfg.closing,
    });
    this.sender = createSender(cfg.framer, this.holds);
  }

  async create(task: New, schemas?: undefined, opts?: query.NameOptions): Promise<Task>;
  async create(
    tasks: New[],
    schemas?: undefined,
    opts?: query.NameOptions,
  ): Promise<Task[]>;

  async create<S extends PayloadSchemas>(
    task: New<S>,
    schemas: S,
    opts?: query.NameOptions,
  ): Promise<Task<S>>;
  async create<S extends PayloadSchemas>(
    tasks: New<S>[],
    schemas: S,
    opts?: query.NameOptions,
  ): Promise<Task<S>[]>;

  async create<S extends PayloadSchemas>(
    task: New<S> | New<S>[],
    schemas?: S,
    { renameIfTaken }: query.NameOptions = {},
  ): Promise<Task<S> | Task<S>[]> {
    const isSingle = !Array.isArray(task);
    const tasks = array.toArray(task);
    const createReq = createReqZ(schemas);
    const createRes = createResZ(schemas);
    const keys = tasks.flatMap(({ key }) => (key == null ? [] : [key]));
    const res = await this.dispatcher.create(
      keys,
      async (dispatchKey) =>
        await this.cfg.unary.send(
          "/task/create",
          { tasks, dispatchKey, renameIfTaken },
          createReq,
          createRes,
        ),
    );
    const sugared = this.sugar<S>(res.tasks as Payload<S>[], schemas);
    sugared.forEach((t) => this.writeThrough(t));
    return isSingle ? sugared[0] : sugared;
  }

  /**
   * Forgets the tasks locally without deleting them on the cluster, for callers
   * whose own endpoint already deleted them. Keeps a later retrieve from serving
   * a deleted task while the delete signal is still in flight.
   */
  dropCached(keys: Key | Key[]): void {
    this.dropLocal(array.toArray(keys));
  }

  private dropLocal(keys: Key[]): destructor.Destructor[] {
    const statuses = keys.flatMap(
      (k) => this.cfg.statuses.ownedBy(resourceID(k))?.key ?? [],
    );
    return [this.store.delete(keys), this.cfg.statuses.store.delete(statuses)];
  }

  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keysArr = array.toArray(keys);
    const drop = () => this.dropLocal(keysArr);
    await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/task/delete",
          { keys: keysArr },
          deleteReqZ,
          emptyResZ,
        ),
    });
    drop();
  }

  /**
   * Edits the task with the key, then makes each channel that its config leaves out,
   * all in one step: when one part fails, the Core keeps none of it. An enabled entry
   * with no channel gets a new one in the folder that its name gives, or at the top
   * level. An entry with a channel keeps it, and its data type changes when the entry
   * needs another one. The Driver gets the config on the next start command.
   * @param acts - The edits, in the form that {@link dispatch} takes.
   * @param options - How to deploy.
   * @returns the stored task.
   * @throws {NotFoundError} if no task has the key, or one of takeFrom.
   * @throws {ValidationError} if two enabled entries write one channel, if a new
   * channel is not valid, or if a task in takeFrom uses a channel together with one
   * that this task does not use.
   * @throws if a task in takeFrom gave up its channels but did not restart or stop. The
   * error names it. The Core keeps the change.
   */
  async provision(
    key: Key,
    acts: Action | Action[] = [],
    { correctUnits, takeFrom }: ProvisionOptions = {},
  ): Promise<Task> {
    await this.settled(key);
    const { payload } = await this.retrieve(key);
    const encoded = array.toArray(acts).map((action) => encode(payload, action));
    const { stop, deploy } = await this.sendProvision(
      { key, actions: encoded, correctUnits, takeFrom },
      provisionReqZ,
    );
    if (takeFrom != null && takeFrom.length > 0) {
      await this.store.retrieve(takeFrom, { refresh: true });
      await this.release({ stop, deploy });
    }
    return await this.retrieve(key);
  }

  /**
   * Stops and restarts tasks that gave up channels, each on its own, so that one that
   * fails keeps no other one on its old config.
   */
  private async release({ stop, deploy }: Restarts): Promise<void> {
    const failures: Error[] = [];
    for (const key of [...stop, ...deploy])
      try {
        await this.redeploy({
          stop: stop.filter((k) => k === key),
          deploy: deploy.filter((k) => k === key),
        });
      } catch (e) {
        const cause = errors.fromUnknown(e);
        const { name } = await this.retrieve(key);
        const action = stop.includes(key) ? "stop" : "restart";
        failures.push(
          new Error(`Failed to ${action} ${name}: ${cause.message}`, { cause }),
        );
      }
    if (failures.length > 1)
      throw new AggregateError(failures, failures.map((e) => e.message).join("\n"));
    if (failures.length > 0) throw failures[0];
  }

  /**
   * Changes where channels get their values, or where outputs send them: to another
   * place on the same device, or on another device of the same type. A channel keeps
   * its name, its data, and every plot and schematic that shows it. The Core makes all
   * the changes or none, so channels can take the places of each other. A running
   * task uses the old source until its next start.
   *
   * On another device, a channel joins the task that uses the device. When no task
   * does, it gets a new task with the same settings, or its task changes its device if
   * all the channels of the task go there.
   * @returns the entries that moved, and the tasks that the Core made or emptied.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {MultipleFoundError} if several projects hold a channel at a path, and no
   * project is given.
   * @throws {PathError} at `changes.<index>` if an address is in use or does not fit
   * the channel, or if no device has the name.
   * @throws {ValidationError} if the Core refuses to deploy a task. The sources then
   * stay changed, and no task stops.
   */
  async changeSource(
    changes: SourceChange | SourceChange[],
    options: ChangeSourceOptions = {},
  ): Promise<SourceChanges> {
    const all = array.toArray(changes);
    const channels = await this.cfg.lookUpChannels(
      all.map((c) => c.channel),
      options.project,
    );
    const res = await this.cfg.unary.send(
      "/task/change-source",
      changeSourceReq(
        all,
        channels.map(({ key }) => key),
        options,
      ),
      changeSourceReqZ,
      sourceChangesZ,
    );
    if (options.dryRun === true) return res;
    await this.store.retrieve(changedTasks(res), { refresh: true });
    if (options.deploy === true) await this.redeploy(res);
    return res;
  }

  /**
   * Deploys and restarts the running tasks that a change of source touches, so that it
   * takes effect. No task stops when the Core refuses one of the deploys.
   * @param changes - The tasks to stop and to deploy.
   * @param options - How to deploy each task.
   * @throws {ValidationError} if the Core refuses a deploy, as {@link provision} does.
   * @throws if a Driver refuses a stop or a start, or does not answer in time.
   */
  async redeploy(
    { stop, deploy }: Restarts,
    options: ProvisionOptions = {},
  ): Promise<void> {
    // One after the other: two deploys can want one name for a new channel.
    for (const task of deploy) await this.provision(task, [], options);
    // One after the other: a task lets go of a channel before the next one takes it.
    const commands = [
      ...stop.map((task) => ({ task, type: "stop" })),
      ...deploy.map((task) => ({ task, type: "start" })),
    ];
    for (const command of commands)
      throwIfFailed(
        await this.executeCommandSync({
          ...command,
          timeout: COMMAND_DEADLINE,
          statusDataZ: z.unknown(),
        }),
      );
  }

  /** Sends a provision, then reads the stored task into the cache. */
  private async sendProvision<Z extends z.ZodType>(
    req: z.input<Z>,
    reqZ: Z,
  ): Promise<z.infer<typeof provisionResZ>> {
    const res = await this.cfg.unary.send("/task/provision", req, reqZ, provisionResZ);
    await this.store.retrieve([res.task.key], { refresh: true });
    return res;
  }

  /**
   * Saves the task to the cluster, and makes each channel that its config leaves out,
   * as {@link provision} does. Creates the task when no task has its key. Otherwise it
   * sets the name, the config, and, when given, the rack. The Driver gets the config on
   * the next start command. A task whose config names devices goes on their rack.
   * @returns the saved task.
   * @throws {ValidationError} if the config names a device that does not exist, if the
   * devices are on different racks, if the config does not fit the task's type, or if
   * {@link provision} refuses it.
   */
  async configure(task: New): Promise<Task>;
  async configure<S extends PayloadSchemas>(task: New<S>, schemas: S): Promise<Task<S>>;

  async configure<S extends PayloadSchemas>(
    task: New<S>,
    schemas?: S,
  ): Promise<Task<S>> {
    const key = await this.save(task, schemas);
    return schemas == null
      ? ((await this.retrieve(key)) as Task<S>)
      : await this.retrieve({ key, schemas });
  }

  private async save<S extends PayloadSchemas>(
    task: New<S>,
    schemas?: S,
  ): Promise<Key> {
    const stored = await this.retrieveStored(task.key);
    if (stored == null)
      try {
        return (await this.sendProvision({ task }, provisionNewReqZ(schemas))).task.key;
      } catch (e) {
        // A concurrent configure of the same new key can win the create.
        if (!ValidationError.matches(e)) throw errors.fromUnknown(e);
        if ((await this.retrieveStored(task.key)) == null) throw errors.fromUnknown(e);
        return await this.save(task, schemas);
      }
    const { name, rack } = task;
    const config =
      schemas == null ? task.config : zod.parse(schemas.config, task.config);
    const actions: Action[] = [
      set({ path: ["name"], value: name }),
      set({ path: ["config"], value: config }),
    ];
    if (rack != null) actions.push(set({ path: ["rack"], value: rack }));
    return (await this.provision(stored.key, actions)).key;
  }

  /** @returns the stored task with the key, or null when there is none. */
  private async retrieveStored(key: Key | undefined): Promise<Task | null> {
    if (key == null || key === uuid.ZERO) return null;
    try {
      return await this.retrieve(key);
    } catch (e) {
      if (NotFoundError.matches(e)) return null;
      throw errors.fromUnknown(e);
    }
  }

  async rename(key: Key, name: string): Promise<void> {
    await this.dispatcher.send(key, [set({ path: ["name"], value: name })]);
  }

  /**
   * Applies actions to the cached task and sends them to the Core. Paths and values
   * take the camelCase form of the cached task.
   * @throws {NotCachedError} if the task is not cached, before any change.
   * @throws {Error} if the task cannot hold an action, before any send.
   * @throws {Error} if the send fails, after the cached task drops the actions.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions));
  }

  /**
   * Resolves once the cached task holds no dispatch that the Core has not echoed, so
   * its config hash is the one the Core holds for the edits made so far.
   */
  async settled(key: Key): Promise<void> {
    await this.dispatcher.settled(key);
  }

  /**
   * Stages actions that commit atomically as one dispatch.
   * @throws {NotCachedError} if the document is not cached.
   */
  beginTransaction(key: Key): actions.Transaction<Action> {
    return this.dispatcher.transaction(key);
  }

  override async retrieve<S extends PayloadSchemas = PayloadSchemas>(
    params: (RetrieveSingleParams | OneParams) & RetrieveSchemas<S>,
  ): Promise<Task<S>>;
  override async retrieve(
    params: Key | RetrieveSingleParams | OneParams,
  ): Promise<Task>;
  override async retrieve<S extends PayloadSchemas = PayloadSchemas>(
    params: (RetrieveMultipleParams | FilterParams) & RetrieveSchemas<S>,
  ): Promise<Task<S>[]>;
  override async retrieve(
    params: Key[] | query.RequestInput<typeof retrieveMultiParamsZ>,
  ): Promise<Task[]>;
  override async retrieve<S extends PayloadSchemas = PayloadSchemas>(
    rawParams:
      Key | Key[] | ((RetrieveParams | OneParams | FilterParams) & RetrieveSchemas<S>),
  ): Promise<Task<S> | Task<S>[]> {
    if (Array.isArray(rawParams))
      return (await super.retrieve(rawParams)) as unknown as Task<S>[];
    if (typeof rawParams === "string")
      return (await super.retrieve(rawParams)) as Task<S>;
    const { schemas, ...params } = rawParams;
    const isSingle = z.validate(singleRetrieveParamsZ, params) || isOneParams(params);
    // Schema-parametrized retrieves validate config/status for one caller;
    // their results are not shared through the cache.
    if (schemas != null) {
      const request = query.dropOne(params);
      if (isOneParams(request) && !z.validate(retrieveParamsZ, request)) {
        const res = singleQueryZ.safeParse(request);
        if (!res.success) throw util.singleQueryError("task", request, res.error);
      }
      const req = retrieveParamsZ.parse(request);
      const { records: sugared } = await this.execRetrieve<S>(req, schemas);
      util.checkForMultipleOrNoResults("task", req, sugared, isSingle);
      return isSingle ? sugared[0] : sugared;
    }
    if (isSingle) return (await super.retrieve(params)) as Task<S>;
    return (await super.retrieve(params)) as unknown as Task<S>[];
  }

  private async execRetrieve<S extends PayloadSchemas = PayloadSchemas>(
    params: RetrieveParams | OneParams | FilterParams,
    schemas?: S,
  ): Promise<query.Answer<Task<S>>> {
    const res = await this.cfg.unary.send(
      "/task/retrieve",
      params,
      retrieveParamsZ,
      retrieveResZ(schemas),
    );
    return { records: this.sugar(res.tasks as Payload<S>[], schemas), seq: res.seq };
  }

  /** Rebuilds a cached task with its cached status attached. */
  private compose(cached: Omit<Task, "status">): Task {
    const st = this.latestStatusOf(cached.key);
    const payload = cached.payload;
    if (st == null) return this.sugar(payload);
    return this.sugar({ ...payload, status: st });
  }

  private downRackStatus(key: rack.Key | undefined): status.Status | undefined {
    if (key == null || primitive.isZero(key)) return undefined;
    const stat = this.cfg.statuses.ownedBy(rack.resourceID(key));
    if (stat == null || isRackHealthy(stat)) return undefined;
    return stat;
  }

  /**
   * Builds the status shown under key while a command is in flight. A rack whose Driver
   * is down answers nothing, so its warning stands in for a wait that would never end.
   */
  private optimisticStatus(cmd: Command, key: status.Key): Status {
    // Carry the last known deploy info forward: zeroing it would make this
    // optimistic status claim the task deployed with an empty config/rack. The status
    // data has a shape only the task type knows, so this status carries none.
    const latest = this.latestStatusOf(cmd.task);
    const owner = resourceID(cmd.task);
    const details = {
      cmd: "",
      configHash: latest?.details.configHash ?? "",
      rack: latest?.details.rack,
    };
    const cached = this.store.get(cmd.task);
    const name = cached?.name ?? latest?.name ?? "";
    const down = this.downRackStatus(cached?.rack);
    if (down == null)
      return status.create<StatusDetailsZodObject>({
        key,
        name,
        owner,
        variant: "loading",
        message: `Sending ${cmd.type} command`,
        details: { ...details, running: true },
      });
    return status.create<StatusDetailsZodObject>({
      key,
      name,
      owner,
      variant: "warning",
      message: down.message,
      description: down.description,
      details: { ...details, cmd: cmd.key, running: false },
    });
  }

  // The command is not written yet, so no echo makes a status for it.
  private showHeldStart(task: Key): destructor.Destructor {
    const held = this.cfg.statuses.ownedBy(resourceID(task));
    // Without the change stream, nothing would replace the status after the send.
    if (held == null || !this.cfg.cache.live) return () => {};
    const latest = this.latestStatusOf(task);
    const shown = status.create<StatusDetailsZodObject>({
      key: held.key,
      name: this.store.get(task)?.name ?? latest?.name ?? "",
      owner: resourceID(task),
      variant: "loading",
      message: "Waiting for the Driver to start",
      details: {
        cmd: "",
        configHash: latest?.details.configHash ?? "",
        rack: latest?.details.rack,
        running: true,
      },
    });
    this.setLocal(shown);
    const over = this.localStatuses.get(shown);
    return () => {
      const { store } = this.cfg.statuses;
      if (over != null && store.get(shown.key) === shown) store.set(over);
    };
  }

  private isUnassigned(key: Key): boolean {
    const cached = this.store.get(key);
    return cached != null && primitive.isZero(cached.rack);
  }

  // Each Driver takes the commands of the tasks on its rack, so none answers a start of
  // a task that has no rack.
  private refuseUnassigned(cmd: Command, key: status.Key): void {
    const pending = this.pendingCommands.get(cmd.task);
    if (pending != null) this.forget(pending);
    const latest = this.latestStatusOf(cmd.task);
    this.setLocal(
      status.create<StatusDetailsZodObject>({
        key,
        name: this.store.get(cmd.task)?.name ?? latest?.name ?? "",
        owner: resourceID(cmd.task),
        variant: "error",
        message: "Failed to start task",
        description:
          "The task has no Driver to run it. Select a device or a Driver for the " +
          "task, then start it again.",
        details: {
          cmd: cmd.key,
          configHash: latest?.details.configHash ?? "",
          rack: latest?.details.rack,
          running: false,
        },
      }),
    );
  }

  private awaitReply(cmd: Command, optimistic: Status): void {
    const previous = this.pendingCommands.get(cmd.task);
    clearTimeout(previous?.timer);
    const earlier = new Set(previous?.earlier);
    if (previous != null) earlier.add(previous.cmd.key);
    const over = this.localStatuses.get(optimistic);
    const answered = over == null ? undefined : status.detailsOf(over)?.cmd;
    if (typeof answered === "string") earlier.add(answered);
    const wasDown = this.downRackStatus(this.store.get(cmd.task)?.rack) != null;
    const pending: PendingCommand = {
      cmd,
      optimistic,
      acknowledged: false,
      wasDown,
      lost: false,
      warned: false,
      earlier,
    };
    this.pendingCommands.set(cmd.task, pending);
    if (!wasDown) this.armDeadline(pending);
  }

  private armDeadline(
    pending: PendingCommand,
    span: TimeSpan = COMMAND_DEADLINE,
  ): void {
    clearTimeout(pending.timer);
    pending.timer = setTimeout(() => this.onUnanswered(pending), span.milliseconds);
  }

  // The write handlers get a status after its event, and a status ends the notification
  // of an older one on its key. So the first warning waits until they have the status.
  private onDriverStatus(pending: PendingCommand): void {
    if (pending.warned) this.onUnanswered(pending);
    else this.armDeadline(pending, TimeSpan.ZERO);
  }

  private forget({ cmd, timer }: PendingCommand): void {
    clearTimeout(timer);
    this.pendingCommands.delete(cmd.task);
  }

  private onRackStatus(rackStatus: status.Status): void {
    for (const [task, pending] of this.pendingCommands) {
      const key = this.store.get(task)?.rack;
      if (key == null || primitive.isZero(key)) continue;
      const rackHeld = this.cfg.statuses.ownedBy(rack.resourceID(key));
      if (rackHeld?.key !== rackStatus.key) continue;
      if (this.downRackStatus(key) != null) this.standInForDownRack(task, pending);
      else if (pending.wasDown && pending.timer == null && !pending.lost)
        this.onDriverBack(pending);
    }
  }

  // A waiting command shows each new problem of its rack, since the Core's outage copy
  // carries no command key and so never answers the command.
  private standInForDownRack(task: Key, pending: PendingCommand): void {
    // A batch stores a reply before it delivers the reply's event.
    const held = this.cfg.statuses.ownedBy(resourceID(task));
    const answered =
      held != null &&
      held !== pending.optimistic &&
      held.variant !== "loading" &&
      status.detailsOf(held)?.cmd === pending.cmd.key;
    if (answered) return;
    clearTimeout(pending.timer);
    pending.timer = undefined;
    pending.wasDown = true;
    pending.lost = false;
    pending.warned = false;
    pending.optimistic = this.optimisticStatus(pending.cmd, pending.optimistic.key);
    this.setLocal(pending.optimistic);
  }

  // The Driver sends the status of each task again when it is back, before or after the
  // status of its rack. Only the Driver says that a task runs, so that status needs no
  // wait. Any other one may be the Core's outage copy.
  private onDriverBack(pending: PendingCommand): void {
    const held = this.cfg.statuses.ownedBy(resourceID(pending.cmd.task));
    if (held != null && !this.localStatuses.has(held) && isRunning(held))
      this.onDriverStatus(pending);
    else this.armDeadline(pending);
  }

  // A reply names its command in details.cmd. The Driver clears cmd on its next status,
  // so the reply is matched on arrival rather than when the deadline fires.
  private onTaskStatus(task: Key, stat: status.Status): void {
    const pending = this.pendingCommands.get(task);
    if (pending == null || this.localStatuses.has(stat)) return;
    const cmd = status.detailsOf(stat)?.cmd;
    if (cmd === pending.cmd.key) {
      this.forget(pending);
      if (stat.variant !== "loading") return;
      // A loading reply acknowledges the command, and a down rack still stands in
      // until the final reply or until the command is taken as lost.
      pending.acknowledged = true;
      pending.lost = false;
      pending.timer = setTimeout(
        () => this.forget(pending),
        FINAL_STATUS_TIMEOUT.milliseconds,
      );
      this.pendingCommands.set(task, pending);
      return;
    }
    if ((!pending.wasDown && !pending.lost) || stat.variant === "loading") return;
    // The Driver answers a later command, so it is done with this one.
    if (typeof cmd === "string" && cmd !== "" && !pending.earlier.has(cmd)) {
      this.forget(pending);
      return;
    }
    // While the rack is down, a task that does not run may be the Core's outage copy.
    const rackDown = this.downRackStatus(this.store.get(task)?.rack) != null;
    if (rackDown && !isRunning(stat)) return;
    this.onDriverStatus(pending);
  }

  // Nothing answered, so the last status of the Driver tells what the task does. A lost
  // stop stays on screen for as long as the task runs.
  private onUnanswered(pending: PendingCommand): void {
    const { cmd, acknowledged, wasDown } = pending;
    clearTimeout(pending.timer);
    pending.timer = undefined;
    const held = this.cfg.statuses.ownedBy(resourceID(cmd.task));
    if (held == null) {
      this.forget(pending);
      return;
    }
    const over = this.localStatuses.get(held);
    const last = defaultStatusZ.safeParse(over === undefined ? held : over).data;
    const running = last?.details.running ?? false;
    // A start in progress can still make the task run.
    const canRun = running || last?.variant === "loading";
    pending.lost = cmd.type === "stop" && canRun && !acknowledged;
    if (!pending.lost) this.forget(pending);
    // An error of the Driver says more than a lost command.
    if (acknowledged || (over === undefined && held.variant === "error")) return;
    const upToDate = last?.details.configHash === this.store.get(cmd.task)?.configHash;
    const inEffect = cmd.type === "stop" ? !running : running && upToDate;
    if (inEffect) {
      if (over != null) this.cfg.statuses.store.set(over);
      return;
    }
    this.setLocal(
      status.create<StatusDetailsZodObject>({
        key: held.key,
        name: pending.optimistic.name,
        owner: resourceID(cmd.task),
        variant: "warning",
        message: `No response to the ${cmd.type} command`,
        description: describeUnanswered(cmd, wasDown, running),
        details: {
          cmd: cmd.key,
          configHash: last?.details.configHash ?? "",
          rack: last?.details.rack,
          running,
        },
      }),
      !pending.warned,
    );
    pending.warned = true;
  }

  // A status that only puts back a warning on screen does not notify again.
  private setLocal(stat: Status, notifies: boolean = true): void {
    const held = this.cfg.statuses.store.get(stat.key);
    const over = held == null ? undefined : this.localStatuses.get(held);
    this.localStatuses.set(stat, over === undefined ? (held ?? null) : over);
    if (notifies) this.cfg.statuses.setLocal(stat);
    else this.cfg.statuses.store.set(stat);
  }

  // The Core never holds a local status, so a fetch would replace it with an older one.
  // Only a streamed write replaces it.
  private holdsLocal(key: Key): boolean {
    const held = this.cfg.statuses.ownedBy(resourceID(key));
    return held != null && this.localStatuses.has(held);
  }

  // Parsed because the status table holds every domain's statuses generically.
  private latestStatusOf(key: Key): Status | undefined {
    const parsed = defaultStatusZ.safeParse(this.cfg.statuses.ownedBy(resourceID(key)));
    return parsed.success ? parsed.data : undefined;
  }

  private writeThrough(task: Task): void {
    this.store.set(task);
    if (task.status != null) this.cfg.statuses.store.set(task.status);
  }

  private hydrate(
    task: Task,
    since: query.Stamp,
    statusSince: query.Stamp,
    seq?: number,
  ): void {
    this.store.ingest(task, { since, seq });
    if (task.status != null && !this.holdsLocal(task.key))
      this.cfg.statuses.store.ingest(task.status, { since: statusSince });
  }

  /**
   * @returns a trigger that reads the channel slots of a task again after each change
   * that can give a slot another name or data type: to the stored task, to a channel or
   * a group, which can take or free a name, or to a record that the config names, such
   * as a device or an ICD.
   */
  private createSlotTrigger(): query.Trigger<Key, Key> {
    const { cache, channels, groups } = this.cfg;
    const attach: query.Trigger<Key, Key>["attach"] = (key, onEvent) => {
      // The config holds the key of its task, which is the key of each answer too.
      const namedIn = (config: unknown): ReadonlySet<record.Key> =>
        new Set(textsIn(config).filter((text) => text !== key));
      let stored = this.store.get(key);
      let named = namedIn(stored?.config);
      const stops = [
        this.store.subscribe((event) => {
          const value = event.variant === "set" ? event.value : undefined;
          // The Core gives the hash, so a config edit counts once the Core stores it.
          const isSame =
            value?.configHash === stored?.configHash &&
            value?.project === stored?.project;
          stored = value;
          if (isSame || value == null) return;
          named = namedIn(value.config);
          onEvent("refetch");
        }, key),
        channels.subscribeBatch((events) => {
          if (events.some(query.isChange)) onEvent("refetch");
        }),
        groups.subscribeBatch((events) => {
          if (events.some(query.isChange)) onEvent("refetch");
        }),
        cache.onRecordChange((changed) => {
          if (named.has(changed)) onEvent("refetch");
        }),
      ];
      // An answer from before the subscription is served with no read, and can be old.
      if (this.slotAnswers.has(key)) onEvent("refetch");
      return () => stops.forEach((stop) => stop());
    };
    return { attach, version: () => this.store.version() };
  }

  /** @returns the key when slotAnswers holds an answer after the read. */
  private async fetchChannelSlots(key: Key): Promise<Key[]> {
    return await this.slotAnswers.track(async (since) => {
      const { tasks } = await this.cfg.unary.send(
        "/task/retrieve",
        { where: { key: { eq: key } }, includeChannelSlots: true },
        retrieveRequestZ,
        retrieveResZ(),
      );
      if (tasks.length === 0) throw new NotFoundError(`task ${key} not found`);
      const [task] = tasks as Payload[];
      const slots = (task.channelSlots ?? []).map((slot) => {
        const path = decodePath(task, slot.path);
        return [path.join(deep.SEPARATOR), { ...slot, path }] as const;
      });
      // The answer can come after the task is deleted.
      if (slots.length > 0 && this.store.status(key) !== "tombstoned")
        this.slotAnswers.ingest(
          key,
          { key, config: task.config, slots: Object.fromEntries(slots) },
          { since },
        );
      return this.slotAnswers.has(key) ? [key] : [];
    });
  }

  private async fetchThrough(req: RetrieveRequest): Promise<query.Answer<Task>> {
    const { store: statuses } = this.cfg.statuses;
    // A status that streams in during the fetch is newer than the fetched one.
    return await statuses.track(async (since) => {
      const answer = await this.execRetrieve({ ...req, includeStatus: true });
      answer.records.forEach((t) => {
        if (t.status != null && !this.holdsLocal(t.key))
          statuses.ingest(t.status, { since });
      });
      return answer;
    });
  }

  private async fetchSingle(q: SingleRequest): Promise<Task> {
    // Task names are not unique, so only a key can answer from the cache.
    const cached = "key" in q ? this.store.get(q.key) : undefined;
    // A cached task without a cached status is ambiguous: the task may have
    // no status or the status may not have synced. Only both count as a hit.
    if (cached != null && this.cfg.statuses.ownedBy(resourceID(cached.key)) != null)
      return this.compose(cached);
    if ("key" in q) {
      // The refresh covers a cached task whose status has not synced.
      const tasks = await this.store.retrieve([q.key], { refresh: true });
      util.checkForMultipleOrNoResults(
        "task",
        { where: { key: { eq: q.key } } },
        tasks,
        true,
      );
      return this.compose(tasks[0]);
    }
    const where = singleWhere(q);
    return await this.store.track(
      async (since) =>
        await this.cfg.statuses.store.track(async (statusSince) => {
          const { records: tasks, seq } = await this.execRetrieve({
            where,
            includeStatus: true,
          });
          util.checkForMultipleOrNoResults("task", { where }, tasks, true);
          this.hydrate(tasks[0], since, statusSince, seq);
          return tasks[0];
        }),
    );
  }

  sugar<S extends PayloadSchemas = PayloadSchemas>(
    payloads: Payload<S>[],
    schemas?: S,
  ): Task<S>[];

  sugar<S extends PayloadSchemas = PayloadSchemas>(
    payload: Payload<S>,
    schemas?: S,
  ): Task<S>;

  sugar<S extends PayloadSchemas = PayloadSchemas>(
    payloads: Payload<S> | Payload<S>[],
    schemas?: S,
  ): Task<S>[] | Task<S> {
    const isSingle = !Array.isArray(payloads);
    const res = array
      .toArray(payloads)
      .map((payload) => new Task(payload, schemas, this.cfg.framer, this.sender));
    return isSingle ? res[0] : res;
  }

  /**
   * Parses a cached task through schemas, so a typed reader never sees an untyped task
   * that another consumer wrote into the cache. A task that fails to parse returns
   * undefined. The result is memoized per schemas and cached task, so the same input
   * always returns the same instance.
   */
  parse<S extends PayloadSchemas>(
    cached: query.Cached<Task> | undefined,
    schemas: S,
  ): query.Cached<Task<S>> | undefined {
    if (cached === undefined) return undefined;
    let p = this.parsed.get(schemas);
    if (p == null) {
      p = { schema: payloadZ(schemas), tasks: new WeakMap(), deleted: new WeakMap() };
      this.parsed.set(schemas, p);
    }
    const { schema, tasks, deleted } = p;
    const parseOne = (t: Task): Task<S> | undefined => {
      if (tasks.has(t)) return tasks.get(t) as Task<S> | undefined;
      const result = schema.safeParse(t.payload);
      // payloadZ types each optional schema as a union with its default, so the parsed
      // payload narrows to the typed one here.
      const typed = result.success
        ? this.sugar(result.data as Payload<S>, schemas)
        : undefined;
      tasks.set(t, typed);
      return typed;
    };
    if (!query.Deleted.matches(cached)) return parseOne(cached);
    const held = deleted.get(cached);
    if (held != null) return held as query.Deleted<Task<S>>;
    const corpse = parseOne(cached.corpse);
    if (corpse === undefined) return undefined;
    const next = new query.Deleted(corpse, cached.deletedAt);
    deleted.set(cached, next);
    return next;
  }

  /**
   * Fills a command's config hash from the cached task row. A command that carries
   * the hash lets the Driver reuse its live instance instead of redeploying.
   */
  private stampConfigHash(cmd: NewCommand): NewCommand {
    if (cmd.configHash != null) return cmd;
    return { ...cmd, configHash: this.store.get(cmd.task)?.configHash };
  }

  /**
   * Sends a command. While the Driver that runs the task is starting, a start waits
   * for it, for at most five seconds from the call.
   * @returns the key of the command.
   * @throws {StartSupersededError} if a newer command for the task replaced a start
   * before it was sent.
   * @throws {Error} if the Driver of a start that waits did not start in time, or runs
   * on another minor version than the Core. The start is not sent then.
   */
  async executeCommand(params: ExecuteCommandParams): Promise<string>;

  /**
   * Sends commands. While a Driver is starting, the starts of its tasks wait for it,
   * for at most five seconds from the call. The other commands do not wait.
   * @returns the key of each command, in the order of the commands.
   * @throws once each command is sent or dropped, if a start was not sent, for a reason
   * that the call with one command gives. It throws a {@link StartSupersededError} only
   * when that is the one reason.
   */
  async executeCommand(params: ExecuteCommandsParams): Promise<string[]>;

  async executeCommand(
    params: ExecuteCommandParams | ExecuteCommandsParams,
  ): Promise<string | string[]> {
    if ("commands" in params)
      return await this.sender.send(
        params.commands.map((c) => this.stampConfigHash(c)),
        this.rackOf,
      );
    return (await this.sender.send([this.stampConfigHash(params)], this.rackOf))[0];
  }

  /**
   * Sends commands and waits for the reply of each task.
   * @returns the final status of each command, in the order of the commands.
   * @throws once the timeout passes, or with the status of a rack once the Driver
   * that runs one of the tasks goes down, or once such a Driver runs on another minor
   * version than the Core, or once the connection to the Core drops.
   * While the Driver of a start is starting, every command waits for it, as in
   * {@link executeCommand}. When the Driver of any other command is starting, it throws
   * the status of the rack and sends nothing.
   */
  async executeCommandSync<StatusData extends z.ZodType = z.ZodNever>(
    params: ExecuteCommandsSyncParams<StatusData>,
  ): Promise<Status<StatusData>[]>;

  /**
   * Sends a command and waits for the reply of the task.
   * @throws once the timeout passes, or with the status of the rack once the Driver
   * that runs the task goes down, or once that Driver runs on another minor version
   * than the Core, or once the connection to the Core drops. When that Driver is
   * starting, a start waits for it as in {@link executeCommand}, and any
   * other command throws the status of the rack and is not sent.
   */
  async executeCommandSync<StatusData extends z.ZodType = z.ZodNever>(
    params: ExecuteCommandSyncParams<StatusData>,
  ): Promise<Status<StatusData>>;

  async executeCommandSync<StatusData extends z.ZodType = z.ZodNever>(
    params:
      ExecuteCommandsSyncParams<StatusData> | ExecuteCommandSyncParams<StatusData>,
  ): Promise<Status<StatusData> | Status<StatusData>[]> {
    if ("commands" in params) {
      const retrieveNames = async () => {
        const { commands } = params;
        const ts = await this.retrieve(query.keysRequest(commands.map((t) => t.task)));
        return ts.map((t) => t.name);
      };
      return await this.sender.sendSync({
        ...params,
        commands: params.commands.map((c) => this.stampConfigHash(c)),
        name: retrieveNames,
        rackOf: this.rackOf,
      });
    }
    const { timeout, timer, statusDataZ, ...command } = params;
    const replies = await this.sender.sendSync({
      commands: [this.stampConfigHash(command)],
      timeout,
      timer,
      statusDataZ,
      name: async () => (await this.retrieve(command.task)).name,
      rackOf: this.rackOf,
    });
    return replies[0];
  }

  // The change stream carries every status, so a wait while it is live opens nothing.
  private readonly openStatuses: StatusOpener = async ({ onStatus, onError }) => {
    const { cache, framer, statuses } = this.cfg;
    if (!cache.live) return await streamStatuses(framer)({ onStatus, onError });
    // A local status is a stand-in reply of this client, not the Driver's.
    const stopWrites = statuses.onWrite((stat, { local }) => {
      if (!local) onStatus(stat);
    });
    const stopDown = cache.onStreamDown(() =>
      onError(new DisconnectedError("The connection to the Core dropped.")),
    );
    return () => {
      stopWrites();
      stopDown();
    };
  };

  private readonly retrieveOwned = async (
    owners: resource.ID[],
  ): Promise<status.Status[]> => {
    const { cache, statuses } = this.cfg;
    // While the change stream is live, it keeps each status that the cache holds.
    const held = cache.live ? owners.map((o) => statuses.ownedBy(o)) : [];
    const cached = held.filter((s) => s != null);
    if (cached.length === owners.length) return cached;
    // The Core leaves out a status that the caller cannot read, and denies nothing.
    return await statuses.retrieveOwned(owners);
  };

  // Reads only cached tasks: a fetch would make a command need read access to its task.
  private readonly rackOf: RackOf = (task) => this.store.get(task)?.rack;
}

/** A command queued for a task. */
export interface NewCommand {
  task: Key;
  type: string;
  args?: {};
  /**
   * The config hash the sender wants running. Left unset, the client fills it from
   * its cached task row.
   */
  configHash?: string;
  /**
   * Whether the Driver refuses a start when configHash is not the hash of the stored
   * config. Pin a start to run only the config that the operator saw.
   */
  pinned?: boolean;
}

interface SendSyncParams<
  StatusData extends z.ZodType,
> extends ExecuteCommandsSyncParams<StatusData> {
  /** Names the tasks in the error of a timeout. */
  name: string | string[] | (() => Promise<string | string[]>);
  rackOf: RackOf;
}

/** Sends the commands of tasks to their Drivers. */
interface CommandSender {
  /** Returns the key of each command. */
  send: (commands: NewCommand[], rackOf: RackOf) => Promise<string[]>;
  /** Waits for the final status of each command. */
  sendSync: <StatusData extends z.ZodType>(
    params: SendSyncParams<StatusData>,
  ) => Promise<Status<StatusData>[]>;
}

/** @param holds - Holds the starts for a Driver that is starting. */
const createSender = (
  frameClient: framer.Client,
  holds?: StartHolds,
): CommandSender => ({
  send: async (commands, rackOf) =>
    await executeCommands({ frameClient, holds, commands, rackOf }),
  sendSync: async (params) =>
    await executeCommandsSync({ ...params, frameClient, holds }),
});

interface CommandRoute {
  frameClient: framer.Client;
  holds?: StartHolds;
}

interface ExecuteCommandsInternalParams extends CommandRoute {
  commands: NewCommand[];
  rackOf: RackOf;
}

interface KeyedCommand extends NewCommand {
  key: string;
}

const keyCommands = (commands: NewCommand[]): KeyedCommand[] =>
  commands.map((c) => ({
    ...c,
    configHash: c.configHash ?? "",
    pinned: c.pinned ?? false,
    key: id.create(),
  }));

const writeCommands = async (
  frameClient: framer.Client,
  commands: KeyedCommand[],
  call?: StartCall,
): Promise<void> => {
  if (call != null && commands.length > 0 && commands.every((c) => call.isDropped(c)))
    return;
  const w = await frameClient.openWriter(COMMAND_CHANNEL_NAME);
  try {
    // A newer command can drop a start while the writer opens.
    const taken = call?.take(commands) ?? commands;
    if (taken.length > 0) {
      // The Driver reads snake_case keys, in args too, which commandZ would preserve.
      await w.write(COMMAND_CHANNEL_NAME, caseconv.camelToSnake(taken));
      call?.onWritten(taken);
    }
  } catch (e) {
    // The write error is the cause; a close error would only hide it.
    await w.close().catch(() => {});
    throw errors.fromUnknown(e);
  }
  await w.close();
};

const executeCommands = async ({
  frameClient,
  holds,
  rackOf,
  commands,
}: ExecuteCommandsInternalParams): Promise<string[]> => {
  const cmds = keyCommands(commands);
  const call = holds?.begin(cmds, rackOf);
  try {
    const starting = (await call?.findStarting()) ?? [];
    const waitingFor = (r?: rack.Key) => cmds.filter((c) => call?.waitsFor(c) === r);
    const ready = waitingFor();
    const sends = starting.map(async (r) => {
      await call?.untilRunning(r);
      await writeCommands(frameClient, waitingFor(r), call);
    });
    if (ready.length > 0 || starting.length === 0)
      sends.push(writeCommands(frameClient, ready, call));
    const failed = (await Promise.allSettled(sends)).find(
      (s) => s.status === "rejected",
    );
    if (failed != null) throw errors.fromUnknown(failed.reason);
    call?.throwIfDropped();
    return cmds.map((c) => c.key);
  } finally {
    call?.end();
  }
};

/** @returns an opener that opens a streamer of statuses for each wait. */
const streamStatuses =
  (frameClient: framer.Client): StatusOpener =>
  async ({ onStatus, onError }) => {
    const streamer = await frameClient.openStreamer(status.SET_CHANNEL_NAME);
    let closed = false;
    const read = async (): Promise<void> => {
      while (true) {
        const frame = await streamer.read();
        if (closed) return;
        for (const str of frame.get(status.SET_CHANNEL_NAME).toStrings())
          onStatus(binary.JSON_CODEC.decodeString(str));
      }
    };
    // A read fails once the wait closes the streamer, and that wait has ended.
    read().catch((e: unknown) => {
      if (!closed) onError(errors.fromUnknown(e));
    });
    const close = () => {
      closed = true;
      streamer.close();
    };
    return close;
  };

interface ExecuteCommandsSyncInternalParams<StatusData extends z.ZodType>
  extends SendSyncParams<StatusData>, CommandRoute {}

const executeCommandsSync = async <StatusData extends z.ZodType = z.ZodNever>({
  frameClient,
  holds,
  commands,
  rackOf,
  timeout = COMMAND_DEADLINE,
  timer: start = timer.start,
  statusDataZ,
  name: taskName,
}: ExecuteCommandsSyncInternalParams<StatusData>): Promise<Status<StatusData>[]> => {
  // No reply would ever end the wait, and no timeout would start.
  if (commands.length === 0) return [];
  const rackKeys = racksOf(commands, rackOf);
  const rackOwners = new Map(
    rackKeys.map((r) => [resource.idToString(rack.resourceID(r)), r]),
  );
  const cmds = keyCommands(commands);
  const cmdKeys = cmds.map((c) => c.key);
  const parsedTimeout = new TimeSpan(timeout);
  const finalTimeout = parsedTimeout.greaterThan(FINAL_STATUS_TIMEOUT)
    ? parsedTimeout
    : FINAL_STATUS_TIMEOUT;
  const { promise, resolve, reject } = Promise.withResolvers<Status<StatusData>[]>();
  // The connection can drop before the wait below starts to await the promise.
  promise.catch(() => {});
  let current: timer.Timer | undefined;
  const timeOutAfter = (span: TimeSpan, passed: TimeSpan = TimeSpan.ZERO): void => {
    current?.cancel();
    current = start(passed.lessThan(span) ? span.sub(passed) : TimeSpan.ZERO);
    void current.expired.then(() => {
      formatTimeoutError(
        taskName,
        span,
        commands.map((c) => c.task),
      ).then(reject, reject);
    });
  };
  const acknowledged = new Set<string>();
  // A loading status shows the Driver still works on its command, so once every
  // command is acknowledged, it starts the wait again.
  const acknowledge = (cmd: string, loading: boolean): void => {
    const first = !acknowledged.has(cmd);
    acknowledged.add(cmd);
    if (acknowledged.size < cmdKeys.length || (!first && !loading)) return;
    timeOutAfter(finalTimeout);
  };
  const replies = new Map<string, Status<StatusData>>();
  const checked = new Set<rack.Key>();
  // The versions of the Driver and the Core do not change in one wait: a restart of
  // the Driver sets a status that ends it, and one of the Core drops the connection.
  const checkVersion = (key: rack.Key): void => {
    if (checked.has(key)) return;
    checked.add(key);
    holds?.cfg.findMismatch(key).then((error) => {
      if (error != null) reject(error);
    }, reject);
  };
  // Statuses for other tasks and racks arrive too. Rack details parse as task details,
  // so the owner tells a rack status apart.
  const onStatus = (decoded: unknown): void => {
    const rackRes = rack.statusZ.safeParse(decoded);
    const owner = rackRes.data?.owner;
    const rackKey =
      owner == null ? undefined : rackOwners.get(resource.idToString(owner));
    if (rackRes.success && rackKey != null) {
      // A Driver that is down or on another minor runs no command, so it ends the wait.
      // Most errors of a Driver that runs leave it able to reply.
      if (rackRes.data.details.running) checkVersion(rackKey);
      else reject(status.toError(rackRes.data));
      return;
    }
    const res = statusZ(statusDataZ).safeParse(decoded);
    if (!res.success) return;
    const state = res.data;
    if (!cmdKeys.includes(state.details.cmd)) return;
    // Any reply acknowledges its command. A loading reply is not the final one.
    acknowledge(state.details.cmd, state.variant === "loading");
    if (state.variant === "loading") return;
    replies.set(state.details.cmd, state);
    if (replies.size === cmdKeys.length) resolve(cmdKeys.map((k) => replies.get(k)!));
  };
  const call = holds?.begin(cmds, rackOf, parsedTimeout);
  let close: destructor.Destructor | undefined;
  let ended = false;
  try {
    const starting = (await call?.findStarting()) ?? [];
    await Promise.all(starting.map(async (r) => await call?.untilRunning(r)));
    call?.throwIfDropped();
    const openStatuses = holds?.cfg.openStatuses ?? streamStatuses(frameClient);
    close = await openStatuses({ onStatus, onError: reject });
    // A Driver that is starting loses the command. The starts have waited for theirs.
    const owners = racksOf(
      cmds.filter(({ type }) => type !== "start"),
      rackOf,
    ).map((r) => rack.resourceID(r));
    if (owners.length > 0) {
      const blocking = (await holds?.cfg.retrieveOwned(owners))?.find(isStarting);
      if (blocking != null) throw status.toError(blocking);
    }
    // The timeout starts once the write ends, so a slow link does not use it up. A hold
    // does, and so does the write that follows it.
    const written = writeCommands(frameClient, cmds, call).then(() => {
      call?.throwIfDropped();
      if (ended || acknowledged.size >= cmdKeys.length) return;
      timeOutAfter(parsedTimeout, starting.length > 0 ? call?.elapsed : undefined);
    });
    // A down Driver can end the wait before the write returns.
    const [, replies] = await Promise.all([written, promise]);
    return replies;
  } finally {
    ended = true;
    current?.cancel();
    close?.();
    call?.end();
  }
};

const racksOf = (commands: NewCommand[], rackOf: RackOf): rack.Key[] => [
  ...new Set(
    commands.flatMap(({ task }) => {
      const key = rackOf(task);
      return key == null || primitive.isZero(key) ? [] : [key];
    }),
  ),
];

const formatTimeoutError = async (
  name: string | string[] | (() => Promise<string | string[]>),
  timeout: TimeSpan,
  key: Key | Key[],
): Promise<Error> => {
  const formattedTimeout = timeout.toString();
  try {
    let names: string[];
    if (typeof name === "string") names = [name];
    else if (Array.isArray(name)) names = name;
    else names = array.toArray(await name());
    const formattedName = strings.naturalLanguageJoin(names);
    return new Error(`Command to ${formattedName} timed out after ${formattedTimeout}`);
  } catch (e) {
    return new Error(
      `Command to task with key ${strings.naturalLanguageJoin(array.toArray(key).map((k) => k.toString()))} timed out after ${formattedTimeout}`,
      { cause: e },
    );
  }
};
