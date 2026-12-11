// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { createOf, reduceAll } from "@/calculation/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  setExpression,
} from "@/calculation/actions.gen";
import {
  type Calculation,
  calculationZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  retrieveRequestZ,
  retrieveResponseZ,
  type Status,
  statusZ,
} from "@/calculation/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/calculation/where.gen";
import type { channel } from "@/channel";
import { group } from "@/group";
import type { query } from "@/query";
import { statused } from "@/statused";
import type { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_calculation_set";
export const DELETE_CHANNEL_NAME = "sy_calculation_delete";
export const ACTION_CHANNEL_NAME = "sy_calculation_action_set";

type Stored = Omit<Calculation, "status">;

const schemas = statused.createSchemas(
  keyZ,
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = util.SingleStatusParams<Key>;

/**
 * A calculation to create. With an output, the calculation writes that virtual
 * channel. With a name in place of an output, the create makes a virtual output with
 * that name, in group and with description if set, typed by the expression.
 */
export interface CreateInput extends Omit<New, "output" | "reads" | "status"> {
  output?: channel.Key;
  name?: string;
  group?: group.Key;
  description?: string;
}

const inputZ = z.object({
  calculation: calculationZ,
  name: z.string(),
  group: group.keyZ.optional(),
  description: z.string(),
});

type Input = z.infer<typeof inputZ>;

export interface ClientConfig extends statused.Config {
  /** The client whose cached channels take the changes to their calculations. */
  channels: channel.Client;
}

/**
 * Client creates, retrieves, changes, and deletes the calculations that write
 * calculated channels. A calculation owns the status that reports whether it computes.
 * The caller can retrieve a calculation only when it can retrieve the calculation, its
 * output, and every channel that it reads.
 */
export class Client extends statused.Client<
  typeof schemas.multiZ,
  Stored,
  Status,
  Action,
  CreateInput,
  "calculations"
> {
  private readonly channels: channel.Client;

  constructor(cfg: ClientConfig) {
    super(cfg, schemas, {
      type: "calculation",
      name: "calculation",
      table: "calculations",
      prose: "calculation",
      path: "/calculation",
      records: "calculations",
      channels: { action: ACTION_CHANNEL_NAME, delete: DELETE_CHANNEL_NAME },
      keyZ,
      recordZ: calculationZ,
      statusZ,
      retrieveResponseZ,
      resourceID,
      strip: ({ status: _, ...calc }: Calculation): Stored => calc,
      request: {
        list: { cursor, compare: compareCursors },
        matches: (c, req) => matches(c, req.where),
        serverComputed: (req) => serverComputed(req.where),
      },
      listFields: LIST_FIELDS,
      actions: { dispatchReqZ, dispatchResZ, scopedActionZ, reduceAll, createOf },
    });
    this.channels = cfg.channels;
  }

  /**
   * Creates calculations. Each input names its output, or holds the name, and the
   * group and description if any, of a virtual output for the create to make. When the client caches
   * an output, the cached channel holds the data type that the Core stored before the
   * create resolves.
   * @throws {ValidationError} if a calculation is not valid, if an input names both or
   * neither of an output and a name, if an input names an output and sets the group or
   * description of one to make, or if an output stores its samples or has another
   * writer.
   * @throws {NotFoundError} if an output does not exist.
   * @throws {AccessDeniedError} if the caller cannot read the data of a channel that a
   * calculation reads, directly or through another calculation.
   * @throws {Error} if the read of a cached output channel fails. The Core created the
   * calculations and refuses a create of the same inputs again, so retrieve them by
   * output instead. The name of an input finds the output that the create made for it.
   */
  override async create(
    input: CreateInput,
    opts?: query.WriteOptions,
  ): Promise<Calculation>;
  override async create(
    inputs: CreateInput[],
    opts?: query.WriteOptions,
  ): Promise<Calculation[]>;
  override async create(
    inputs: CreateInput | CreateInput[],
    opts: query.WriteOptions = {},
  ): Promise<Calculation | Calculation[]> {
    const isSingle = !Array.isArray(inputs);
    const parsed: Input[] = array
      .toArray(inputs)
      .map(({ output, name, group, description, ...rest }) => ({
        calculation: zod.parse(
          calculationZ,
          { ...rest, output: output ?? 0 },
          { label: "calculation" },
        ),
        name: name ?? "",
        group,
        description: description ?? "",
      }));
    const created = await this.createParsed(
      parsed.map(({ calculation }) => calculation),
      parsed,
      inputZ,
      opts,
    );
    await this.readOutputs(created.map(({ output }) => output));
    return isSingle ? created[0] : created;
  }

  /**
   * Applies actions to a calculation, in order, in one transaction. A refused action
   * changes nothing. When the client caches the output channel of the calculation, the
   * cached channel holds the data type that the Core stored before the dispatch
   * resolves.
   * @param key - The key of the calculation.
   * @param actions - The actions to apply, such as a {@link setExpression}.
   * @throws {Error} if the cached calculation cannot hold an action, before any send.
   * @throws {ExpressionChangedError} if a {@link setExpression} has a base and an
   * expression that both differ from the stored expression.
   * @throws {NotFoundError} if no calculation has the key.
   * @throws {ValidationError} if an action or the result is not valid.
   * @throws {AccessDeniedError} if the caller cannot retrieve the calculation or a
   * channel it reads after the actions.
   * @throws {Error} if the read of the cached output channel fails. The Core applied
   * the actions, so a send of the same actions again is safe.
   */
  override async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await super.dispatch(key, actions);
    await this.readOutputs(this.outputsOf([key]));
  }

  /**
   * Deletes calculations with their statuses. The output of each one stays as a channel
   * that no calculation writes. When the client caches an output, the cached channel
   * holds no calculation before the delete resolves. A key with no calculation is not
   * an error.
   * @throws {Error} if the read of a cached output channel fails. The Core deleted the
   * calculations, so a delete of the same keys again is safe.
   */
  override async delete(keys: Key | Key[], opts?: query.WriteOptions): Promise<void> {
    const outputs = this.outputsOf(array.toArray(keys));
    await super.delete(keys, opts);
    await this.readOutputs(outputs);
  }

  /** @returns the keys of the cached channels that the calculations write. */
  private outputsOf(keys: Key[]): channel.Key[] {
    const calcs = new Set(keys);
    return this.channels.store
      .get(
        ({ payload }) => payload.calculation != null && calcs.has(payload.calculation),
      )
      .map(({ key }) => key);
  }

  /** Reads again each channel among outputs that the client caches. */
  private async readOutputs(outputs: channel.Key[]): Promise<void> {
    const { store } = this.channels;
    await store.retrieve(
      outputs.filter((key) => store.has(key)),
      { refresh: true },
    );
  }

  /**
   * Sets the expression of a calculation. The Core infers the data type of its output
   * from the new expression. When the client caches the output channel, the cached
   * channel holds the new data type before the set resolves.
   * @param key - The key of the calculation.
   * @param expression - The new expression.
   * @param base - The stored expression that the edit started from. When it is set and
   * differs from the stored expression, the Core changes nothing, unless the stored
   * expression is already the new one.
   * @throws {ExpressionChangedError} if base is set, and base and expression both
   * differ from the stored expression. The error carries the stored expression.
   * @throws {NotFoundError} if no calculation has the key.
   * @throws {ValidationError} if the expression is empty or does not compile.
   * @throws {AccessDeniedError} if the caller cannot retrieve the calculation, or a
   * channel the new expression reads.
   * @throws {Error} if the read of the cached output channel fails. The Core set the
   * expression, so a set of the same expression again is safe.
   */
  async setExpression(key: Key, expression: string, base?: string): Promise<void> {
    await this.dispatch(key, setExpression({ expression, base }));
  }
}
