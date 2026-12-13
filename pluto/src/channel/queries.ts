// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AccessDeniedError,
  actions,
  calculation,
  channel,
  DataType,
  ExpressionChangedError,
  query,
} from "@synnaxlabs/client";
import {
  control,
  deep,
  errors,
  primitive,
  scheduler,
  TimeSpan,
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
import { resolveIcon } from "@/channel/resolveIcon";
import { Flux } from "@/flux";
import { flux } from "@/flux/aether";
import { Synnax } from "@/synnax";

/**
 * The description of a channel without its outer whitespace, checked by the rule the
 * Core stores it under.
 */
export const descriptionZ = z
  .string()
  .trim()
  .pipe(channel.payloadZ.shape.description.unwrap());

export const formSchema = channel.payloadZ
  .required({ expression: true })
  .extend({
    name: channel.nameZ,
    description: descriptionZ,
    dataType: DataType.z.transform((v) => v.toString()),
    requires: channel.keyZ.array().optional(),
  })
  .refine(
    (v) => !v.isIndex || DataType.z.parse(v.dataType).equals(DataType.TIMESTAMP),
    {
      message: "Index channel must have data type TIMESTAMP",
      path: ["dataType"],
    },
  )
  .refine((v) => v.isIndex || v.index !== 0 || v.virtual || v.expression !== "", {
    message: "Data channel must have an index",
    path: ["index"],
  });

export const formPath = deep.path<z.infer<typeof formSchema>>();

export const calculatedFormSchema = formSchema.safeExtend({
  expression: z
    .string()
    .min(1, "Expression must not be empty")
    .refine((v) => v.includes("return"), {
      message: "Expression must contain a return statement",
    }),
});

export const calculatedFormPath = deep.path<z.infer<typeof calculatedFormSchema>>();

const ZERO_OPERATION: channel.Operation = {
  type: "none",
  resetChannel: 0,
  duration: TimeSpan.ZERO,
};

// The form edits operations[0], so a channel without operations loads as "none".
const channelToFormValues = (ch: channel.Channel) => ({
  ...ch.payload,
  dataType: ch.dataType.toString(),
  operations: ch.operations.length > 0 ? ch.operations : [ZERO_OPERATION],
});

export type { RetrieveMultipleQuery, RetrieveQuery } from "@/channel/aether/queries";

export const ZERO_FORM_VALUES: z.infer<
  typeof formSchema | typeof calculatedFormSchema
> = {
  key: 0,
  name: "",
  index: 0,
  dataType: DataType.FLOAT32.toString(),
  builtin: false,
  isIndex: false,
  leaseholder: 0,
  virtual: false,
  expression: "",
  calculated: false,
  concurrency: control.Concurrency.exclusive,
  operations: [ZERO_OPERATION],
  description: "",
};

export const { use, useResult, useEnsure, createSelector, createResultSelector } =
  Flux.createRetrieve<RetrieveQuery, channel.Channel>(retrieveDefinition);

export const useResultName = createResultSelector(({ name }) => name);

export const useResultIsIndex = createResultSelector(({ isIndex }) => isIndex);

/** Compared by variant and message: a heartbeat that changes neither is silenced. */
export const useResultStatus: Flux.UseResult<
  RetrieveQuery,
  channel.Status | undefined
> = createResultSelector(
  ({ status }) => status,
  (a, b) => a?.variant === b?.variant && a?.message === b?.message,
);

export const useResultDataType = createResultSelector(
  ({ dataType }) => dataType,
  (a, b) => a.equals(b),
);

/**
 * The icon of the channel, and whether it is built-in or virtual. Compared by value: a
 * status heartbeat is silenced.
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
const isNew = ({ key }: Pick<channel.Payload, "key">): boolean => primitive.isZero(key);

type FormValues = z.infer<typeof formSchema | typeof calculatedFormSchema>;

/**
 * @returns the actions that save the expression and the operations of values to the
 * calculation that writes the channel. The set of the expression carries the stored
 * expression that its edit started from, so the Core refuses it when the stored
 * expression changed since.
 */
const calculationEdits = (
  stored: FormValues | undefined,
  base: FormValues | undefined,
  values: FormValues,
): calculation.Action[] => {
  const edits: calculation.Action[] = [];
  if (stored?.expression !== values.expression)
    edits.push(
      calculation.setExpression({
        expression: values.expression,
        base: base?.expression,
      }),
    );
  if (!deep.equal(stored?.operations, values.operations))
    edits.push(
      calculation.set({
        path: ["operations"],
        value: calculation.fromChannelOperations(values.operations),
      }),
    );
  return edits;
};

/** @throws {AccessDeniedError} if the Core sent no key, as it does to a subject that
 * cannot retrieve the calculation. */
const calculationOf = (values: FormValues): calculation.Key => {
  if (values.calculation == null)
    throw new AccessDeniedError(
      "cannot retrieve the calculation that writes the channel",
    );
  return values.calculation;
};

const updateForm = async ({
  client,
  set,
  value,
  stored,
  base,
  discard,
}: Flux.FormUpdateParams<typeof formSchema | typeof calculatedFormSchema>) => {
  const values = value();
  if (values.requires != null) delete values.requires;
  values.description = descriptionZ.parse(values.description);
  if (isNew(values)) {
    const ch = await client.channels.create(values);
    set(formPath.key, ch.key);
    return;
  }
  const channelEdits: channel.Action[] = actions.diffFields(
    channel.payloadZ,
    stored,
    values,
    ["description"],
  );
  const edits = calculationEdits(stored, base, values);
  if (edits.length === 0) {
    if (channelEdits.length > 0)
      await client.channels.dispatch(values.key, channelEdits);
    return;
  }
  const key = calculationOf(values);
  // The channel edits carry no base, so when the calculation edit after them fails, no
  // base that the Core no longer holds stays in the form.
  if (channelEdits.length > 0) await client.channels.dispatch(values.key, channelEdits);
  try {
    await client.calculations.dispatch(key, edits);
  } catch (e) {
    if (e instanceof ExpressionChangedError)
      discard(calculatedFormPath.expression, e.expression);
    throw errors.fromUnknown(e);
  }
};

export type FormQuery = RetrieveQuery;

const formMountListeners: Flux.CreateFormParams<
  FormQuery,
  typeof formSchema | typeof calculatedFormSchema
>["mountListeners"] = ({ client, query: { key }, reset }) =>
  client.channels.watch({ key }).onChange((result) => {
    if (query.isLive(result)) reset(channelToFormValues(result));
  });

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
  mountListeners: formMountListeners,
});

/**
 * A form that creates a calculated channel or edits one. The save of an edit leaves the
 * name, so the caller can show what a rename changes before it renames the channel.
 */
export const useCalculatedForm = Flux.createForm<
  FormQuery,
  typeof calculatedFormSchema
>({
  name: "calculated channel",
  schema: calculatedFormSchema,
  initialValues: ZERO_FORM_VALUES,
  isNew,
  retrieve: retrieveInitialFormValues,
  getCached: getCachedFormValues,
  update: updateForm,
  mountListeners: formMountListeners,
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
   * match the query. The filter gets the cached channel without its status or path.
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

export interface SetDescriptionParams {
  key: channel.Key;
  /** The description of the channel. An empty one removes it. */
  description: string;
}

export const { useUpdate: useSetDescription } = Flux.createUpdate<SetDescriptionParams>(
  {
    name: RESOURCE_NAME,
    verbs: verbs.UPDATE,
    update: async ({ client, data }) => {
      const { key } = data;
      const value = descriptionZ.parse(data.description);
      await client.channels.dispatch(
        key,
        channel.set({ path: ["description"], value }),
      );
      return data;
    },
  },
);
