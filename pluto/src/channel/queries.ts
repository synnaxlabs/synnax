// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Declarations of the exports below name the status schema types of the client.
import {
  AccessDeniedError,
  actions,
  calculation,
  channel,
  DataType,
  group,
  PathError,
  project,
  query,
  type status as _status,
  type Synnax as Client,
} from "@synnaxlabs/client";
import {
  control,
  deep,
  errors,
  primitive,
  scheduler,
  TimeSpan,
  unit,
  verbs,
} from "@synnaxlabs/x";
import { useEffect } from "react";
import * as z from "zod";

import {
  PLURAL_RESOURCE_NAME,
  RESOURCE_NAME,
  retrieveDefinition,
  retrieveMultipleDefinition,
  type RetrieveMultipleQuery,
  type RetrieveQuery,
} from "@/channel/aether/queries";
import { expressionRefusal } from "@/channel/expressionRefusal";
import { resolveIcon } from "@/channel/resolveIcon";
import { Flux } from "@/flux";
import { flux } from "@/flux/aether";
import { Synnax } from "@/synnax";

/**
 * The name that a form holds for a channel, without its outer whitespace. The form of a
 * channel with no name holds its handle.
 */
const nameZ = z
  .string()
  .trim()
  .min(1, "Name is required")
  .pipe(channel.payloadZ.shape.name.unwrap());

/**
 * The description of a channel without its outer whitespace, checked by the rule the
 * Core stores it under.
 */
export const descriptionZ = z
  .string()
  .trim()
  .pipe(channel.payloadZ.shape.description.unwrap());

export const formSchema = channel.payloadZ
  .pick({
    key: true,
    leaseholder: true,
    virtual: true,
    concurrency: true,
    group: true,
    project: true,
    description: true,
  })
  .extend({
    name: nameZ,
    description: descriptionZ,
    dataType: DataType.z.transform((v) => v.toString()),
    requires: channel.keyZ.array().optional(),
  });

export const formPath = deep.path<z.infer<typeof formSchema>>();

/**
 * An operation as the calculated form edits it. A save leaves out an operation of type
 * "none", so "none" alone stands for a calculation with no operations.
 */
const formOperationZ = calculation.windowZ.extend({
  type: z.enum(["none", ...calculation.OPERATION_TYPES]),
  /** The interval at which the operation resets, or zero for no timer. */
  duration: TimeSpan.z,
});

type FormOperation = z.infer<typeof formOperationZ>;

/** The output channel and the calculation that writes it. */
export const calculatedFormSchema = z.object({
  /** The key of the output channel, zero until the Core creates it. */
  key: channel.keyZ,
  calculation: calculation.keyZ.optional(),
  name: nameZ,
  group: group.keyZ.optional(),
  project: project.keyZ.optional(),
  description: descriptionZ,
  units: channel.unitUseZ.array(),
  expression: z
    .string()
    .min(1, "Expression must not be empty")
    .refine((v) => v.includes("return"), {
      error: "Expression must contain a return statement",
    }),
  operations: formOperationZ.array(),
  /** The one channel whose samples time the output, or 0 when the user names none. */
  primary: channel.keyZ,
  /**
   * Whether the last text that the language server read does not read primary, so that
   * a save drops a primary that the Core refuses.
   */
  primaryUnread: z.boolean(),
  /** The channels that the stored expression reads, as its last compile found them. */
  reads: channel.keyZ.array(),
});

export const calculatedFormPath = deep.path<z.infer<typeof calculatedFormSchema>>();

const ZERO_OPERATION: FormOperation = { type: "none", duration: TimeSpan.ZERO };

const channelToFormValues = (ch: channel.Channel): z.infer<typeof formSchema> => ({
  key: ch.key,
  name: channel.displayName(ch),
  leaseholder: ch.leaseholder,
  dataType: ch.dataType.toString(),
  virtual: ch.virtual,
  concurrency: ch.concurrency,
  group: ch.group,
  project: ch.project,
  description: ch.description,
});

export type { RetrieveMultipleQuery, RetrieveQuery } from "@/channel/aether/queries";

export const ZERO_FORM_VALUES: z.infer<typeof formSchema> = {
  key: 0,
  name: "",
  dataType: DataType.FLOAT32.toString(),
  leaseholder: 0,
  virtual: false,
  concurrency: control.Concurrency.exclusive,
  description: "",
};

export const {
  use,
  useResult,
  useEnsure,
  useTombstone,
  createSelector,
  createResultSelector,
} = Flux.createRetrieve<RetrieveQuery, channel.Channel>(retrieveDefinition);

/** The text that names the channel to a person: its name, or its handle. */
export const useName = createSelector(channel.displayName);

/** The text that names the channel to a person: its name, or its handle. */
export const useResultName = createResultSelector(channel.displayName);

/**
 * The key of the calculation that writes the channel, when the caller can retrieve
 * it.
 */
export const useResultCalculation = createResultSelector(
  ({ payload }) => payload.calculation,
);

export const useResultDataType = createResultSelector(
  ({ dataType }) => dataType,
  (a, b) => a.equals(b),
);

const unitOf = (ch: channel.Channel): string =>
  unit.measures(ch.dataType) ? ch.unit : "";

/** The unit of the numbers in the channel, empty when it has none. */
export const useResultUnit = createResultSelector(unitOf);

/**
 * @returns the unit of the numbers in the channel, empty when it has none or the key is
 * zero, and undefined when the client does not hold the channel.
 */
export const cachedUnit = (client: Client, key: channel.Key): string | undefined => {
  if (primitive.isZero(key)) return "";
  const ch = client.channels.watch(key).getCached();
  return query.isLive(ch) ? unitOf(ch) : undefined;
};

/**
 * The icon of the channel, and whether it is built-in or virtual. Compared by value.
 */
export const useResultKind = createResultSelector(
  (ch) => ({
    icon: resolveIcon(ch.payload),
    builtin: ch.builtin,
    virtual: ch.virtual,
  }),
  (a, b) => a.icon === b.icon && a.builtin === b.builtin && a.virtual === b.virtual,
);

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  channel.Channel[]
>(retrieveMultipleDefinition);

const { useResult: useResultCountLimitedQuery, useRefresh: useRefreshCountLimited } =
  Flux.createRetrieve<Record<string, never>, number>({
    name: "channel count",
    retrieve: async ({ client }) => await client.channels.countLimited(),
    retryUnreachable: true,
  });

const COUNT_REFRESH_DEBOUNCE = TimeSpan.milliseconds(100);

/**
 * @returns how many channels count against the license channel limit, fetched again
 * after channel changes.
 */
export const useResultCountLimited = (): Flux.Result<number> => {
  const client = Synnax.use();
  const refresh = useRefreshCountLimited();
  useEffect(() => {
    if (client == null) return;
    // The cache keeps the count of an earlier mount, which missed the changes since.
    refresh({});
    const debounced = scheduler.debounce(() => refresh({}), COUNT_REFRESH_DEBOUNCE);
    const release = client.channels.store.subscribeBatch((events) => {
      if (events.some(query.isChange)) debounced();
    });
    return () => {
      debounced.cancel();
      release();
    };
  }, [client, refresh]);
  return useResultCountLimitedQuery({});
};

export type CountWithinQuery = { group: group.Key };

const { useResult: useResultCountWithinQuery, useRefresh: useRefreshCountWithin } =
  Flux.createRetrieve<CountWithinQuery, number>({
    name: "channel count",
    retrieve: async ({ client, query: { group } }) =>
      await client.channels.countWithin(group),
    retryUnreachable: true,
  });

const COUNT_WITHIN_REFRESH_INTERVAL = TimeSpan.seconds(1);

/**
 * @returns how many channels a folder holds, with the channels of every folder under
 * it. Channel and folder changes fetch it again, at most once a second.
 */
export const useResultCountWithin = ({
  group,
}: CountWithinQuery): Flux.Result<number> => {
  const client = Synnax.use();
  const refresh = useRefreshCountWithin();
  useEffect(() => {
    if (client == null) return;
    // The cache keeps the count of an earlier mount, which missed the changes since.
    refresh({ group });
    const throttled = scheduler.throttle(
      () => refresh({ group }),
      COUNT_WITHIN_REFRESH_INTERVAL,
    );
    const releaseChannels = client.channels.store.subscribeBatch((events) => {
      if (events.some(query.isChange)) throttled();
    });
    const releaseGroups = client.groups.store.subscribeBatch((events) => {
      if (events.some(query.isChange)) throttled();
    });
    return () => {
      throttled.cancel();
      releaseChannels();
      releaseGroups();
    };
  }, [client, refresh, group]);
  return useResultCountWithinQuery({ group });
};

const retrieveInitialFormValues = async ({
  query: { key },
  client,
}: Flux.RetrieveParams<FormQuery>) =>
  channelToFormValues(await client.channels.retrieve(key));

const getCachedFormValues = ({
  client,
  query: { key },
}: Flux.RetrieveParams<FormQuery>) => {
  const cached = client.channels.watch({ key }).getCached();
  return query.isLive(cached) ? channelToFormValues(cached) : undefined;
};

/** A channel that the Core has not created has the zero key. */
const isNew = ({ key }: { key: channel.Key }): boolean => primitive.isZero(key);

/** The project that a create names. A channel in a folder takes its project. */
const projectOfNew = ({
  group,
  project,
}: Pick<channel.New, "group" | "project">): project.Key | undefined =>
  group == null ? project : undefined;

/**
 * Creates with fn. The Core makes the handle from the name, so a refusal of the handle
 * goes on the field of the name.
 */
const createNamed = async <T>(fn: () => Promise<T>): Promise<T> => {
  try {
    return await fn();
  } catch (e) {
    if (PathError.matchExact(e) && e.path.at(-1) === "handle")
      throw new PathError("name", e.error);
    throw errors.fromUnknown(e);
  }
};

const updateForm = async ({
  client,
  set,
  value,
  stored,
}: Flux.FormUpdateParams<typeof formSchema>) => {
  const values = value();
  if (values.requires != null) delete values.requires;
  values.name = nameZ.parse(values.name);
  values.description = descriptionZ.parse(values.description);
  if (isNew(values)) {
    const { key: _, ...created } = values;
    const ch = await createNamed(() =>
      client.channels.create({ ...created, project: projectOfNew(values) }),
    );
    set(formPath.key, ch.key);
    return;
  }
  const edits: channel.Action[] = actions.diffFields(channel.payloadZ, stored, values, [
    "description",
  ]);
  if (edits.length > 0) await client.channels.dispatch(values.key, edits);
};

export type FormQuery = RetrieveQuery;

/**
 * A form that creates a channel or edits one. The save of an edit leaves the name, so
 * the caller can show what a rename changes before it renames the channel.
 */
export const useForm = Flux.createForm<FormQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  statusName: ({ name }) => name,
  isNew,
  retrieve: retrieveInitialFormValues,
  getCached: getCachedFormValues,
  update: updateForm,
  mountListeners: ({ client, query: { key }, reset }) =>
    client.channels.watch({ key }).onChange((result) => {
      if (query.isLive(result)) reset(channelToFormValues(result));
    }),
});

type CalculatedFormValues = z.infer<typeof calculatedFormSchema>;

export const ZERO_CALCULATED_FORM_VALUES: CalculatedFormValues = {
  key: 0,
  name: "",
  description: "",
  units: [],
  expression: "",
  operations: [ZERO_OPERATION],
  primary: 0,
  primaryUnread: false,
  reads: [],
};

/**
 * Saves with the primary of values, and again with none when the Core refuses a primary
 * that the form marks as unread. The mark can be out of date, as it comes from the last
 * text that the language server read. The Core compiles the text of the save.
 * @param save - Saves with a primary, or with none for 0.
 */
const saveWithPrimary = async <T>(
  { primary, primaryUnread }: CalculatedFormValues,
  save: (primary: channel.Key) => Promise<T>,
): Promise<T> => {
  try {
    return await save(primary);
  } catch (e) {
    const err = errors.fromUnknown(e);
    const refused = PathError.matchExact(err) && err.path.at(-1) === "primary";
    if (!primaryUnread || !refused) throw err;
    return await save(0);
  }
};

/** @returns the form's operations, one for each operation of the calculation. */
const toFormOperations = (ops: calculation.Operation[]): FormOperation[] => {
  if (ops.length === 0) return [ZERO_OPERATION];
  return ops.map((op) =>
    op.type === "derivative"
      ? { ...ZERO_OPERATION, type: "derivative" }
      : { type: op.type, reset: op.reset, duration: op.duration ?? TimeSpan.ZERO },
  );
};

/**
 * @returns the operations of a calculation that the form's operations stand for. The
 * form holds copies of its values, so a duration it loaded is a plain object until the
 * schema parses it.
 */
const fromFormOperations = (ops: FormOperation[]): calculation.Operation[] =>
  calculation.operationZ.array().parse(
    ops.flatMap((op) => {
      if (op.type === "none") return [];
      if (op.type === "derivative") return [{ type: "derivative" }];
      const { type, duration, reset } = op;
      const out: Record<string, unknown> = { type };
      if (!TimeSpan.z.parse(duration).isZero) out.duration = duration;
      if (reset != null) out.reset = reset;
      return [out];
    }),
  );

/** Returns whether both lists stand for the same operations of a calculation. */
const sameOperations = (a: FormOperation[], b: FormOperation[]): boolean =>
  deep.equal(fromFormOperations(a), fromFormOperations(b));

const toCalculatedFormValues = (
  ch: channel.Channel,
  calc: calculation.Calculation,
): CalculatedFormValues => ({
  key: ch.key,
  calculation: calc.key,
  name: channel.displayName(ch),
  group: ch.group,
  description: ch.description,
  units: calc.units,
  expression: calc.expression,
  operations: toFormOperations(calc.operations),
  primary: calc.primary ?? 0,
  primaryUnread: false,
  reads: calc.reads,
});

/**
 * @returns the key of the calculation that writes a channel.
 * @throws {AccessDeniedError} if key is absent, as the Core leaves it out for a
 * subject that cannot retrieve the calculation.
 */
const calculationOf = (key: calculation.Key | undefined): calculation.Key => {
  if (key == null)
    throw new AccessDeniedError(
      "cannot retrieve the calculation that writes the channel",
    );
  return key;
};

const retrieveCalculatedFormValues = async ({
  query: { key },
  client,
}: Flux.RetrieveParams<FormQuery>) => {
  const ch = await client.channels.retrieve(key);
  const calc = await client.calculations.retrieve({
    key: calculationOf(ch.payload.calculation),
  });
  return toCalculatedFormValues(ch, calc);
};

/** @returns the form's values from the cached channel and calculation, if both are. */
const cachedCalculatedFormValues = (
  client: Client,
  key: channel.Key,
): CalculatedFormValues | undefined => {
  const ch = client.channels.watch({ key }).getCached();
  if (!query.isLive(ch)) return undefined;
  const calcKey = ch.payload.calculation;
  if (calcKey == null) return undefined;
  const calc = client.calculations.watch({ key: calcKey }).getCached();
  return query.isLive(calc) ? toCalculatedFormValues(ch, calc) : undefined;
};

/**
 * Creates the calculation of values with primary, or with none for 0.
 * @throws the Core's error. A refusal that names no field throws without its path, as
 * that holds only the place of the calculation in the request.
 */
const createCalculation = async (
  client: Client,
  values: CalculatedFormValues,
  primary: channel.Key,
): Promise<calculation.Calculation> => {
  try {
    return await client.calculations.create({
      name: nameZ.parse(values.name),
      group: values.group,
      project: projectOfNew(values),
      description: descriptionZ.parse(values.description),
      expression: values.expression,
      operations: fromFormOperations(values.operations),
      primary: primary === 0 ? undefined : primary,
    });
  } catch (e) {
    // The status shows each cause, so e as the cause would show the same text twice.
    if (PathError.matchExact(e) && deep.equal(e.path, ["calculations", "0"]))
      throw e.error;
    throw errors.fromUnknown(e);
  }
};

/**
 * @returns the actions that save the expression and the operations of values, and
 * primary, to the calculation. They leave out the stored primary, which the Core
 * removes when the new expression does not read it.
 */
const calculationEdits = (
  stored: CalculatedFormValues | undefined,
  values: CalculatedFormValues,
  primary: channel.Key,
): calculation.Action[] => {
  const edits: calculation.Action[] = [];
  if (stored?.expression !== values.expression)
    edits.push(calculation.setExpression({ expression: values.expression }));
  for (const { channel } of stored?.units ?? [])
    if (!values.units.some((u) => u.channel === channel))
      edits.push(calculation.followUnit({ channel }));
  if (!sameOperations(stored?.operations ?? [], values.operations))
    edits.push(
      calculation.set({
        path: ["operations"],
        value: fromFormOperations(values.operations),
      }),
    );
  if ((stored?.primary ?? 0) !== primary)
    edits.push(
      primary === 0
        ? calculation.remove({ key: "primary" })
        : calculation.set({ path: ["primary"], value: primary }),
    );
  return edits;
};

const updateCalculatedForm = async ({
  client,
  set,
  value,
  stored,
}: Flux.FormUpdateParams<typeof calculatedFormSchema>) => {
  const values = value();
  if (isNew(values)) {
    const calc = await createNamed(() =>
      saveWithPrimary(
        values,
        async (primary) => await createCalculation(client, values, primary),
      ),
    );
    set(calculatedFormPath.calculation, calc.key);
    set(calculatedFormPath.key, calc.output);
    return;
  }
  await saveWithPrimary(values, async (primary) => {
    const edits = calculationEdits(stored, values, primary);
    if (edits.length === 0) return;
    await client.calculations.dispatch(calculationOf(values.calculation), edits);
  });
};

/**
 * A form that creates a calculated channel or edits its calculation. The save of an
 * edit leaves the name, the folder, and the description of the channel.
 */
export const useCalculatedForm = Flux.createForm<
  FormQuery,
  typeof calculatedFormSchema
>({
  name: "calculated channel",
  schema: calculatedFormSchema,
  initialValues: ZERO_CALCULATED_FORM_VALUES,
  isNew,
  refusalText: (path, message) =>
    path === String(calculatedFormPath.expression) ? expressionRefusal(message) : null,
  retrieve: retrieveCalculatedFormValues,
  getCached: ({ client, query: { key } }) => cachedCalculatedFormValues(client, key),
  update: updateCalculatedForm,
  mountListeners: ({ client, query: { key }, reset, value }) => {
    const resetFromCache = () => {
      const values = cachedCalculatedFormValues(client, key);
      if (values == null) return;
      // An edit names its operation by position. The stored list drops one set to
      // "none", so the form keeps its own list while that stands for the stored one.
      const { operations } = value();
      if (sameOperations(operations, values.operations)) values.operations = operations;
      reset(values);
    };
    // The channel names its calculation, so the calculation watch follows the channel.
    let watched: calculation.Key | undefined;
    let stopCalculation: (() => void) | undefined;
    const onChannel = () => {
      const ch = client.channels.watch({ key }).getCached();
      const calcKey = query.isLive(ch) ? ch.payload.calculation : undefined;
      if (calcKey !== watched) {
        stopCalculation?.();
        watched = calcKey;
        stopCalculation =
          calcKey == null
            ? undefined
            : client.calculations.watch({ key: calcKey }).onChange(resetFromCache);
      }
      resetFromCache();
    };
    onChannel();
    const stopChannel = client.channels.watch({ key }).onChange(onChannel);
    return () => {
      stopChannel();
      stopCalculation?.();
    };
  },
});

export type ListQuery = channel.RetrieveMultipleParams;

const normalizeListQuery = <Q extends ListQuery>(query: Q): Q => ({
  ...query,
  where: { builtin: { eq: false }, ...query.where },
});

export interface UseListReturn extends Flux.UseListReturn<
  channel.Key,
  channel.Channel
> {
  /**
   * Returns whether the list's query and filter take the channel, read from the cache
   * with no network. Null when the cache holds no channel of key, or only the Core can
   * match the query. The filter gets the cached channel without its path.
   */
  matches: (key: channel.Key) => boolean | null;
}

/** Lists the channels that are not built-in, unless the query sets `where.builtin`. */
export const useList = ({
  query: base,
  filter,
  ...rest
}: Omit<
  Flux.UseListParams<ListQuery, channel.Channel>,
  "itemQuery" | "name"
> = {}): UseListReturn => {
  const client = Synnax.use();
  const listQuery = base === null ? null : normalizeListQuery(base ?? {});
  const list = Flux.useList((c) => c.channels, {
    ...rest,
    filter,
    name: PLURAL_RESOURCE_NAME,
    query: listQuery,
    itemQuery: (key) => ({ key }),
  });
  const matches = (key: channel.Key): boolean | null => {
    if (listQuery == null) return false;
    if (client == null) return null;
    const ch = client.channels.store.get(key);
    if (ch == null) return null;
    if (filter != null && !filter(ch)) return false;
    return client.channels.watch(listQuery).matches(key);
  };
  return { ...list, matches };
};

export const { useResult: useResultList } = Flux.createRetrieve<
  ListQuery,
  channel.Channel[]
>({
  name: PLURAL_RESOURCE_NAME,
  normalizeQuery: normalizeListQuery,
  ...flux.listReads(({ client, query }) => client.channels.watch(query)),
});

/**
 * Reads the channels that {@link useResultList} gives for the query. The hook can start
 * with an old answer, from when its list was last watched. This read gets such a list
 * from the Core again.
 */
export const retrieveList = async (
  client: Client,
  query: ListQuery,
): Promise<channel.Channel[]> =>
  (await client.channels.watch(normalizeListQuery(query)).retrieve()).records;

export interface RenameParams extends Pick<channel.Payload, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data, onOptimisticComplete }) => {
    const { key, name } = data;
    await client.channels.rename(key, name, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export type EditParams = {
  key: channel.Key;
  /** The new description. An empty one removes it. Absent, the description stays. */
  description?: string;
  /** The new data type. Absent, the data type stays. Stored samples keep theirs. */
  dataType?: string;
  /** The unit of new samples. Stored samples keep theirs. Absent, the unit stays. */
  unit?: string;
  /** The right text of units that the channel has had, for every sample in them. */
  unitLabels?: channel.LabelUnitPayload[];
};

/** @returns the actions of an edit, in the order that the Core applies them. */
export const editActions = ({
  description,
  dataType,
  unit,
  unitLabels,
}: Omit<EditParams, "key">): channel.Action[] => {
  const actions: channel.Action[] = [];
  if (description != null)
    actions.push(
      channel.set({ path: ["description"], value: descriptionZ.parse(description) }),
    );
  if (dataType != null)
    actions.push(channel.set({ path: ["data_type"], value: dataType }));
  if (unit != null) actions.push(channel.setUnit({ unit }));
  if (unitLabels != null) actions.push(...unitLabels.map(channel.labelUnit));
  return actions;
};

/** Edits the properties of one channel together, so a refused edit changes none. */
export const { useUpdate: useEdit } = Flux.createUpdate<EditParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const actions = editActions(data);
    if (actions.length > 0) await client.channels.dispatch(data.key, actions);
    return data;
  },
});
