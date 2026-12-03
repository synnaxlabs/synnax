// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import { useState } from "react";
import { z } from "zod";

import { Analytics } from "@/platform/analytics";
import { Session } from "@/session";

const exceptionZ = z.object({ details: Status.exceptionDetailsZ });

/** The session, and the fields the notifications fold identical statuses on. */
const identity = (
  session: string | undefined,
  { variant, name, message, description }: Status.Status,
): string => JSON.stringify([session, variant, name, message, description]);

/**
 * Returns a function that reports each error status the Console shows. Every error
 * marks the moment in the recording with `error_shown`, and one that carries an
 * exception also goes to error tracking. A repeated error reports once per session.
 */
const createStatusReporter = (
  sink: Analytics.Sink,
  store: Session.Store,
): ((status: Status.Status) => void) => {
  const reported = new Set<string>();
  return (status) => {
    if (status.variant !== "error") return;
    const key = identity(Session.Analytics.selectSessionID(store.getState()), status);
    if (reported.has(key)) return;
    reported.add(key);
    sink.capture("error_shown", {});
    const parsed = exceptionZ.safeParse(status);
    if (parsed.success)
      sink.exception({ error: parsed.data.details.error, heading: status.message });
  };
};

/** Returns a reporter of shown errors for this window, over the window's sink. */
export const useStatusReporter = (): ((status: Status.Status) => void) => {
  const sink = Analytics.use();
  const store = Session.useStore();
  const [report] = useState(() => createStatusReporter(sink, store));
  return report;
};
