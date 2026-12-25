// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import type { ReactElement } from "react";

import { Core } from "@/core";
import { Native } from "@/native";

export interface FailureProps extends Omit<
  Status.SummaryProps,
  "status" | "variant" | "message" | "description"
> {
  /** Whether to leave out the text of the error. */
  hideError?: boolean;
}

/** Says that the last change failed, and why. Empty when it did not. */
export const Failure = ({
  hideError = false,
  ...rest
}: FailureProps): ReactElement | null => {
  const { request } = Native.useCore();
  if (request?.error == null) return null;
  return (
    <Status.Summary
      level="small"
      variant="error"
      message={Core.describeFailure(request.change)}
      description={hideError ? undefined : installation.toSentence(request.error)}
      {...rest}
    />
  );
};
