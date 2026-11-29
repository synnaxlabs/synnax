// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  actions,
  channel,
  DataType,
  type group,
  query,
  type Synnax as Client,
  UniqueViolationError,
  ValidationError,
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
import { z } from "zod";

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

export const formSchema = channel.payloadZ
  .required({ expression: true })
  .extend({
    name: channel.nameZ,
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
  internal: false,
  isIndex: false,
  leaseholder: 0,
  virtual: false,
  expression: "",
  concurrency: control.Concurrency.exclusive,
  operations: [ZERO_OPERATION],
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
 * The icon of the channel, and whether it is internal or virtual. Compared by value: a
 * status heartbeat is silenced.
 */
export const useResultKind = createResultSelector(
  (ch) => ({
    icon: resolveIcon(ch.payload),
    internal: ch.internal,
    virtual: ch.virtual,
  }),
  (a, b) => a.icon === b.icon && a.internal === b.internal && a.virtual === b.virtual,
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

/**
 * @returns a sentence that says what holds the name that a new channel was refused, and
 * where it sits. The Core refuses a name that a channel holds, or that a folder beside
 * the new channel holds.
 */
const describeTakenName = async (
  client: Client,
  { name, group: folder }: Pick<channel.Payload, "name" | "group">,
): Promise<string> => {
  const where = async (g?: group.Key): Promise<string> =>
    g == null
      ? "at the top"
      : `in folder "${(await client.groups.retrieve({ key: g })).name}"`;
  const named = await client.channels.retrieve({ where: { name: { eq: name } } });
  const holder = named.find((ch) => ch.group === folder) ?? named.at(0);
  const kind = holder == null ? "folder" : "channel";
  const at = await where(holder == null ? folder : holder.group);
  return `A ${kind} named "${name}" already exists ${at}. Pick another name.`;
};

/**
 * Refuses a name that another channel or folder holds. Its message ends with the Core's
 * refusal, so the status gives that text once and not again as the cause.
 */
class TakenNameError extends ValidationError {
  toStatus(): { description: string } {
    return { description: this.message };
  }
}

/** A channel that the Core has not created has the zero key. */
const isNew = ({ key }: Pick<channel.Payload, "key">): boolean => primitive.isZero(key);

const updateForm = async ({
  client,
  set,
  value,
  stored,
}: Flux.FormUpdateParams<typeof formSchema | typeof calculatedFormSchema>) => {
  const values = value();
  if (values.requires != null) delete values.requires;
  if (isNew(values)) {
    try {
      const ch = await client.channels.create(values);
      set(formPath.key, ch.key);
    } catch (exc) {
      if (!UniqueViolationError.matches(exc)) throw errors.fromUnknown(exc);
      const refusal = errors.fromUnknown(exc).message;
      // A failed lookup of the holder leaves a sentence that names no place.
      const sentence = await describeTakenName(client, values).catch(
        (lookupErr: unknown) => {
          console.error(`failed to find what holds the name ${values.name}`, lookupErr);
          return `The name "${values.name}" is taken. Pick another name.`;
        },
      );
      throw new TakenNameError(`${sentence} The Core refused it: ${refusal}.`, {
        cause: exc,
      });
    }
    return;
  }
  const edits: channel.Action[] = actions.diffFields(channel.payloadZ, stored, values, [
    "expression",
    "operations",
  ]);
  if (stored?.name !== values.name)
    edits.unshift(channel.rename({ name: values.name }));
  if (edits.length > 0) await client.channels.dispatch(values.key, edits);
};

export type FormQuery = RetrieveQuery;

const formMountListeners: Flux.CreateFormParams<
  FormQuery,
  typeof formSchema | typeof calculatedFormSchema
>["mountListeners"] = ({ client, query: { key }, reset }) =>
  client.channels.watch({ key }).onChange((result) => {
    if (query.isLive(result)) reset(channelToFormValues(result));
  });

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
  where: { internal: { eq: false }, ...query.where },
});

/** Lists the channels that are not internal, unless the query sets `where.internal`. */
export const useList = ({
  query,
  ...rest
}: Omit<
  Flux.UseListParams<ListQuery, channel.Channel>,
  "itemQuery" | "name"
> = {}): Flux.UseListReturn<channel.Key, channel.Channel> =>
  Flux.useList((client) => client.channels, {
    ...rest,
    name: PLURAL_RESOURCE_NAME,
    query: query === null ? null : normalizeListQuery(query ?? {}),
    itemQuery: (key) => ({ key }),
  });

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

export type DeleteParams = channel.Key | channel.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.channels.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});
