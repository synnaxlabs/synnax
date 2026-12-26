// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  NotFoundError,
  type rack,
  status,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
import { useState } from "react";

import type { BlockedReason } from "@/platform/rack/racks";

export interface UseHostListingParams<T> {
  /** The rack whose Driver looks, or 0 before the person picks one. */
  rack: rack.Key;
  /** Why the Driver cannot look now, or null when it can. */
  blocked: BlockedReason | null;
  /** What the Driver finds, as a plural noun, such as "serial ports". */
  name: string;
  /**
   * Asks the scan task of the Driver. It throws a NotFoundError when the rack has no
   * such task.
   */
  list: (client: Client, rack: rack.Key) => Promise<T>;
  /** Whether the Driver found nothing. */
  isEmpty: (found: T) => boolean;
  /** @returns what to check when the Driver on the named rack finds nothing. */
  describeEmpty: (rack: string) => string;
}

type Result<T> =
  | { variant: "loading" }
  | { variant: "found"; found: T }
  | { variant: "note"; note: status.Status };

interface State<T> {
  rack: rack.Key;
  result: Result<T>;
  last: T | null;
}

export interface UseHostListingReturn<T> {
  /** Asks the Driver again. */
  find: () => void;
  /** Why the Driver cannot look now, or null when it can. */
  blocked: string | null;
  loading: boolean;
  /** What the Driver found, or null before its answer and when it found nothing. */
  found: T | null;
  /** Why there is nothing to pick, once the Driver answers or cannot. */
  note: status.Status | null;
  /** The last thing found on any rack. It stays during a request. */
  last: T | null;
}

const NO_RACK = "Select the Driver to connect from";

const ask = async <T>(
  client: Client | null,
  { rack: key, name, list, isEmpty, describeEmpty }: UseHostListingParams<T>,
): Promise<Result<T>> => {
  if (client == null) throw new DisconnectedError();
  let found: T | null = null;
  try {
    found = await list(client, key);
  } catch (e) {
    // The Driver makes its scan task when it starts. A Driver that failed to, or that
    // is older than the task, has none to ask.
    if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
  }
  if (found != null && !isEmpty(found)) return { variant: "found", found };
  const r = await client.racks.retrieve({ key });
  return {
    variant: "note",
    note: status.create(
      found == null
        ? {
            variant: "warning",
            message: `This Driver cannot list ${name}`,
            description: `Restart the Driver on ${r.name}. If that does not help, update it.`,
          }
        : {
            variant: "info",
            message: `The Driver found no ${name}`,
            description: describeEmpty(r.name),
          },
    ),
  };
};

/** Asks the Driver on a rack what its host has, such as its serial ports. */
export const useHostListing = <T>(
  params: UseHostListingParams<T>,
): UseHostListingReturn<T> => {
  const client = Synnax.use();
  const [state, setState] = useState<State<T> | null>(null);
  const { rack, name, blocked } = params;
  const last = state?.last ?? null;
  const request = async (): Promise<void> => {
    const pending: State<T> = { rack, result: { variant: "loading" }, last };
    setState(pending);
    let result: Result<T>;
    try {
      result = await ask(client, params);
    } catch (e) {
      result = {
        variant: "note",
        note: status.fromException(e, `Failed to list ${name}`),
      };
    }
    const next: State<T> = {
      rack,
      result,
      last: result.variant === "found" ? result.found : last,
    };
    // A newer request, such as one to another Driver, keeps its own result.
    setState((s) => (s === pending ? next : s));
  };
  const result = state?.rack === rack ? state.result : null;
  return {
    find: () => void request(),
    blocked: blocked?.message ?? (rack === 0 ? NO_RACK : null),
    loading: result?.variant === "loading",
    found: result?.variant === "found" ? result.found : null,
    note: result?.variant === "note" ? result.note : null,
    last,
  };
};
