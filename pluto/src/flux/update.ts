// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { query, status, Synnax as Client } from "@synnaxlabs/client";
import { useDebouncedCallback } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { type CrudeTimeSpan, type destructor, state, type verbs } from "@synnaxlabs/x";
import { useState } from "react";
import type { z } from "zod";

import { type Refusal, refusalOf } from "@/flux/errors";
import {
  errorResult,
  type InitialStatusDetailsContainer,
  loadingResult,
  nullClientResult,
  parseInitialStatusDetails,
  type Result,
  type ResultStatus,
  resultStatusDetails,
  successResult,
} from "@/flux/result";
import { Synnax } from "@/synnax";

/** What an update implementation receives. */
export interface UpdateParams<
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
> {
  data: Input;
  client: Client;
  setStatus: (setter: state.SetArg<ResultStatus<StatusDetails>>) => void;
  onOptimisticComplete: (data: Output) => Promise<void>;
}

/** Params for {@link createUpdate}. */
export type CreateUpdateParams<
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
> = {
  name: string;
  verbs: verbs.Verbs;
  update: (
    params: UpdateParams<Input, Output, StatusDetails>,
  ) => Promise<Output | false>;
} & InitialStatusDetailsContainer<StatusDetails>;

/** Options for one run of an update. */
export interface UpdateOptions extends query.FetchOptions {
  /**
   * Shows a field that the Core refused where the user entered it. Return true when it
   * shows, and the update adds no status.
   */
  onRefused?: (refusal: Refusal) => boolean;
}

/** The callbacks that run an update. */
export interface UpdateMethods<Input extends query.Data> {
  /** Runs the update and reports a failure as an error status. */
  update: (data: Input, opts?: UpdateOptions) => void;
  /** Runs the update and resolves to whether it succeeded. */
  updateAsync: (data: Input, opts?: UpdateOptions) => Promise<boolean>;
}

interface ObservableUpdateParams<
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
> {
  debounce?: CrudeTimeSpan;
  onChange: state.Setter<Result<Input | undefined, StatusDetails>>;
  beforeUpdate?: (
    params: BeforeUpdateParams<Input>,
  ) => Promise<Input | boolean> | Input | boolean;
  afterOptimistic?: (params: AfterOptimisticParams<Output>) => Promise<void> | void;
  afterSuccess?: (params: AfterSuccessParams<Output>) => Promise<void> | void;
  afterFailure?: (params: AfterFailureParams<Input>) => Promise<void> | void;
  /**
   * Shows the error of a failed update in place, such as at the field that it is
   * about. Return true for an error it shows, so no notification repeats it.
   */
  showError?: (error: unknown) => boolean;
}

export interface BeforeUpdateParams<Data extends query.Data> {
  /** Side-effect undos run in reverse order when the update fails. */
  rollbacks: destructor.Destructor[];
  client: Client;
  data: Data;
}

export interface AfterOptimisticParams<Output extends query.Data> {
  /** Side-effect undos run in reverse order when the update fails. */
  rollbacks: destructor.Destructor[];
  client: Client;
  data: Output;
}

export interface AfterSuccessParams<Output extends query.Data> {
  client: Client;
  data: Output;
}

export interface AfterFailureParams<Data extends query.Data> {
  client: Client;
  status: status.Status<typeof status.exceptionDetailsSchema, z.ZodLiteral<"error">>;
  data: Data;
}

export interface UseDirectUpdateParams<
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
> extends Omit<ObservableUpdateParams<Input, Output, StatusDetails>, "onChange"> {}

/** Return value for `useUpdate`: the update callbacks plus its own result state. */
export type UseDirectUpdateReturn<
  Input extends query.Data,
  StatusDetails extends z.ZodType = z.ZodNever,
> = Result<Input | undefined, StatusDetails> & UpdateMethods<Input>;

export interface UseUpdate<
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
> {
  (
    params?: UseDirectUpdateParams<Input, Output, StatusDetails>,
  ): UseDirectUpdateReturn<Input, StatusDetails>;
}

/** The hooks {@link createUpdate} builds for one mutation. */
export interface CreateUpdateReturn<
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
> {
  useUpdate: UseUpdate<Input, Output, StatusDetails>;
}

interface RunParams<
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
> extends Omit<ObservableUpdateParams<Input, Output, StatusDetails>, "debounce"> {
  client: Client | null;
  addStatus: Status.Adder;
  name: string;
  verbs: verbs.Verbs;
  update: (
    params: UpdateParams<Input, Output, StatusDetails>,
  ) => Promise<Output | false>;
}

const run = async <
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
>(
  {
    client,
    addStatus,
    onChange,
    update,
    name,
    verbs: { present, past, participle },
    beforeUpdate,
    afterOptimistic,
    afterSuccess,
    afterFailure,
    showError,
  }: RunParams<Input, Output, StatusDetails>,
  data: Input,
  { signal, onRefused }: UpdateOptions = {},
): Promise<boolean> => {
  const rollbacks: destructor.Destructor[] = [];
  const runRollbacks = () => {
    rollbacks.reverse().forEach((rollback) => {
      try {
        rollback();
      } catch (error) {
        console.error(`failed to rollback changes to ${name}`, error);
      }
    });
  };

  if (client == null) {
    onChange((p) =>
      nullClientResult(
        `${present} ${name}`,
        resultStatusDetails<Input | undefined, StatusDetails>(p),
      ),
    );
    return false;
  }

  try {
    onChange((p) =>
      loadingResult(
        `${participle} ${name}`,
        p.data,
        resultStatusDetails<Input | undefined, StatusDetails>(p),
      ),
    );

    if (beforeUpdate != null) {
      const updatedValue = await beforeUpdate({ client, data, rollbacks });
      if (signal?.aborted === true) return false;
      if (updatedValue === false) {
        onChange(successResult(`${past} ${name}`, data));
        runRollbacks();
        return false;
      }
      if (updatedValue !== true) data = updatedValue;
    }

    const setStatus = (setter: state.SetArg<ResultStatus<StatusDetails>>) =>
      onChange((p) => {
        const nextStatus = state.resolve(setter, p.status);
        return {
          ...p,
          status: nextStatus,
          variant: nextStatus.variant,
        } as Result<Input | undefined, StatusDetails>;
      });

    const onOptimisticComplete = async (output: Output): Promise<void> => {
      if (signal?.aborted === true) return;
      await afterOptimistic?.({ client, data: output, rollbacks });
    };

    const output = await update({ client, data, setStatus, onOptimisticComplete });
    if (signal?.aborted === true) return false;
    onChange((p) =>
      successResult(
        `${past} ${name}`,
        data,
        resultStatusDetails<Input | undefined, StatusDetails>(p),
      ),
    );
    if (output === false) return false;
    await afterSuccess?.({ client, data: output });
    return true;
  } catch (error) {
    runRollbacks();
    if (signal?.aborted === true) return false;

    const result = errorResult(`${present} ${name}`, error);
    const { status } = result;
    onChange(result);
    const refusal = refusalOf(error);
    const shown =
      showError?.(error) === true || (refusal != null && onRefused?.(refusal) === true);
    if (!shown) addStatus(status);
    await afterFailure?.({ client, status, data });
    return false;
  }
};

const useObservable = <
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
>(
  params: ObservableUpdateParams<Input, Output, StatusDetails> &
    CreateUpdateParams<Input, Output, StatusDetails>,
): UpdateMethods<Input> => {
  const {
    onChange,
    update,
    name,
    verbs,
    debounce = 0,
    beforeUpdate,
    afterOptimistic,
    afterSuccess,
    afterFailure,
    showError,
  } = params;
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const runUpdate = (data: Input, opts?: UpdateOptions): Promise<boolean> =>
    run(
      {
        client,
        addStatus,
        onChange,
        update,
        name,
        verbs,
        beforeUpdate,
        afterOptimistic,
        afterSuccess,
        afterFailure,
        showError,
      },
      data,
      opts,
    );
  const handleUpdate = useDebouncedCallback(
    (data: Input, opts?: UpdateOptions) => {
      void runUpdate(data, opts);
    },
    debounce,
    [runUpdate],
  );
  return { update: handleUpdate, updateAsync: runUpdate };
};

const useDirect = <
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
>(
  params: UseDirectUpdateParams<Input, Output, StatusDetails> &
    CreateUpdateParams<Input, Output, StatusDetails>,
): UseDirectUpdateReturn<Input, StatusDetails> => {
  const { name, verbs, ...restParams } = params;
  const initialStatusDetails = parseInitialStatusDetails<StatusDetails>(params);
  const [result, setResult] = useState<Result<Input | undefined, StatusDetails>>(() =>
    successResult<Input | undefined, StatusDetails>(
      `${verbs.past} ${name}`,
      undefined,
      initialStatusDetails,
    ),
  );
  const methods = useObservable<Input, Output, StatusDetails>({
    ...restParams,
    initialStatusDetails,
    verbs,
    name,
    onChange: setResult,
  });
  return { ...result, ...methods };
};

/**
 * Builds the hooks that run one mutation against a Core, applying the change to the
 * cache before the request returns and rolling it back on failure. Call it once per
 * mutation, at module scope.
 */
export const createUpdate = <
  Input extends query.Data,
  Output extends query.Data = Input,
  StatusDetails extends z.ZodType = z.ZodNever,
>(
  createParams: CreateUpdateParams<Input, Output, StatusDetails>,
): CreateUpdateReturn<Input, Output, StatusDetails> => ({
  useUpdate: (params: UseDirectUpdateParams<Input, Output, StatusDetails> = {}) =>
    useDirect<Input, Output, StatusDetails>({
      ...params,
      ...createParams,
    }),
});
