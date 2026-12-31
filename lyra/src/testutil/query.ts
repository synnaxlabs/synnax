// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Config, getConfig, prettyDOM } from "@testing-library/react";

interface WaitConfig extends Config {
  /** True while a wait tries its callback. */
  _disableExpensiveErrorDiagnostics?: boolean;
}

/**
 * Returns a `getElementError` for the `configure` of Testing Library that prints the
 * DOM only outside a wait. A wait builds an error on each failed try, and a print of a
 * large DOM on each try can use up the wait. A wait that times out prints the DOM once.
 * @param maxLength - The most characters of the DOM to print. Defaults to the limit of
 * Testing Library.
 */
export const createElementError =
  (maxLength?: number): Config["getElementError"] =>
  (message, container) => {
    const waiting = (getConfig() as WaitConfig)._disableExpensiveErrorDiagnostics;
    const dom = waiting === true ? false : prettyDOM(container, maxLength);
    const error = new Error([message, dom].filter(Boolean).join("\n\n"));
    error.name = "TestingLibraryElementError";
    return error;
  };
