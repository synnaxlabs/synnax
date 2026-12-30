// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import type { destructor } from "@synnaxlabs/x";
import { useEffect } from "react";

/**
 * Keeps the text that a cell shows, or null while it loads, until a call to the
 * function that it returns.
 */
export type PublishText = (
  cellKey: string,
  text: string | null,
) => destructor.Destructor;

const [ShownText, usePublish] = context.create<PublishText>({
  defaultValue: () => () => {},
  displayName: "Table.ShownText",
});

/** ShownText receives the text of each cell that draws its value on the page. */
export { ShownText };

/**
 * Gives a copy of the table the text that a cell shows. A value that the canvas draws
 * needs none, because the worker has it.
 * @param text - Null while the cell loads what it shows.
 */
export const useShownText = (cellKey: string, text?: string | null): void => {
  const publish = usePublish();
  useEffect(
    () => (text === undefined ? undefined : publish(cellKey, text)),
    [publish, cellKey, text],
  );
};
