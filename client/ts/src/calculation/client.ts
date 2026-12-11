// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array } from "@synnaxlabs/x";

import { actions } from "@/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  setExpression,
} from "@/calculation/actions.gen";
import type { Key } from "@/calculation/types.gen";
import type { channel } from "@/channel";

export interface ClientConfig {
  unary: UnaryClient;
  /** The client whose cached channels take the changes to their calculations. */
  channels: channel.Client;
}

/** Changes the calculations that write calculated channels. */
export class Client {
  private readonly send: actions.SendDispatch<Key, Action>;
  private readonly channels: channel.Client;

  constructor({ unary, channels }: ClientConfig) {
    this.send = actions.sender(
      unary,
      "/calculation/dispatch",
      dispatchReqZ,
      dispatchResZ,
    );
    this.channels = channels;
  }

  /**
   * Applies actions to a calculation, in order, in one transaction. A refused action
   * changes nothing. When the client caches the output channel of the calculation, the
   * cached channel holds the expression, operations, and data type that the Core stored
   * before the dispatch resolves.
   * @param key - The key of the calculation.
   * @param actions - The actions to apply, such as a {@link setExpression}.
   * @throws {ExpressionChangedError} if a {@link setExpression} has a base and an
   * expression that both differ from the stored expression. The error carries the
   * stored expression.
   * @throws {NotFoundError} if no calculation has the key.
   * @throws {ValidationError} if an action or the result is not valid.
   * @throws {AccessDeniedError} if the caller cannot retrieve the calculation or a
   * channel it reads after the actions.
   * @throws {Error} the error of the read of the cached output channel. The Core
   * applied the actions, so a send of the same actions again is safe.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.send(key, array.toArray(actions), "");
    const { store } = this.channels;
    const outputs = store.get((ch) => ch.payload.calculation === key);
    if (outputs.length > 0)
      await store.retrieve(
        outputs.map((ch) => ch.key),
        { refresh: true },
      );
  }

  /**
   * Sets the expression of a calculation. The Core infers the data type of its output
   * from the new expression. When the client caches the output channel, the cached
   * channel holds the new expression and data type before the set resolves.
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
   * @throws {Error} the error of the read of the cached output channel. The Core set
   * the expression, so a set of the same expression again is safe.
   */
  async setExpression(key: Key, expression: string, base?: string): Promise<void> {
    await this.dispatch(key, setExpression({ expression, base }));
  }
}
