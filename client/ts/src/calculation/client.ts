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

/** Changes the calculations that write calculated channels. */
export class Client {
  private readonly send: actions.SendDispatch<Key, Action>;

  constructor(unary: UnaryClient) {
    this.send = actions.sender(
      unary,
      "/calculation/dispatch",
      dispatchReqZ,
      dispatchResZ,
    );
  }

  /**
   * Applies actions to a calculation, in order, in one transaction. A refused action
   * changes nothing.
   * @param key - The key of the calculation.
   * @param actions - The actions to apply, such as a {@link setExpression}.
   * @throws {ExpressionChangedError} if a {@link setExpression} has a base and an
   * expression that both differ from the stored expression. The error carries the
   * stored expression.
   * @throws {NotFoundError} if no calculation has the key.
   * @throws {ValidationError} if an action or the result is not valid.
   * @throws {AccessDeniedError} if the caller cannot retrieve the calculation or a
   * channel it reads after the actions.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.send(key, array.toArray(actions), "");
  }

  /**
   * Sets the expression of a calculation. The Core infers the data type of its output
   * from the new expression.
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
   */
  async setExpression(key: Key, expression: string, base?: string): Promise<void> {
    await this.dispatch(key, setExpression({ expression, base }));
  }
}
