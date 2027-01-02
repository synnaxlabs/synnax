// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { errors, type state } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useState } from "react";

import { Core } from "@/platform/core";

/** Why the last login attempt opened no session, and what to do now. */
export interface Notice {
  variant: "error" | "warning";
  message: string;
  /** What the attempt was for. A login when absent. */
  purpose?: Core.Purpose;
}

type Value = [notice: Notice | null, setNotice: state.PureSetter<Notice | null>];

const [Context, useNotice] = context.create<Value>({
  displayName: "Auth.NoticeContext",
  defaultValue: [null, () => {}],
});

/** Returns the notice of the login card, which a return from a provider also sets. */
export { useNotice };

export const NoticeProvider = ({ children }: PropsWithChildren): ReactElement => {
  const [notice, setNotice] = useState<Notice | null>(null);
  return <Context value={[notice, setNotice]}>{children}</Context>;
};

/** Says why a provider login ended, or null for an error that has no such text. */
export const providerNotice = (error: unknown): Notice | null => {
  if (Core.UnfinishedLoginError.matches(error))
    return {
      variant: "warning",
      message: `${errors.fromUnknown(error).message} Log in again.`,
    };
  const message = Core.providerRefusal(error);
  return message == null ? null : { variant: "error", message };
};
