// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, type reference } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { strings } from "@synnaxlabs/x";

import { Synnax } from "@/synnax";

/** The most records that the status of a paste names. */
const MAX_NAMES = 5;

// The warning for a paste whose items lost their links to these records.
const createWarning = (leftOut: reference.LeftOut[]): Status.Crude => {
  const counts = new Map<string, number>();
  for (const { noun } of leftOut) counts.set(noun, (counts.get(noun) ?? 0) + 1);
  const lost = [...counts].map(([noun, n]) => strings.count(n, noun));
  const names = leftOut.flatMap(({ name }) => (name == null ? [] : [`\`${name}\``]));
  const shown = names.slice(0, MAX_NAMES);
  const rest = leftOut.length - shown.length;
  if (rest > 0 && shown.length > 0) shown.push(`${rest} more`);
  const one = leftOut.length === 1;
  const subject = strings.naturalLanguageJoin(shown, one ? "It" : "They");
  return {
    variant: "warning",
    message: `Pasted without ${strings.naturalLanguageJoin(lost)}`,
    description:
      `${subject} ${one ? "belongs" : "belong"} to another project or Core. ` +
      `Set ${one ? "a new one" : "new ones"} on the pasted items.`,
  };
};

/**
 * @returns a function that reads copied items as a document can hold them, and shows a
 * warning when they lose a link. See {@link reference.Client.paste}. It throws a
 * DisconnectedError when no Core is connected.
 */
export const useFit = (): (<T>(params: reference.PasteParams<T>) => Promise<T>) => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  return async (params) => {
    if (client == null) throw new DisconnectedError("Cannot paste: no Core connected.");
    const { value, leftOut } = await client.references.paste(params);
    if (leftOut.length > 0) addStatus(createWarning(leftOut));
    return value;
  };
};
