// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import type { ReactElement } from "react";

export interface FailureProps {
  error?: string | null;
  className?: string;
}

/** Failure shows why an action failed, and a screen reader reads it at once. */
export const Failure = ({ error, className }: FailureProps): ReactElement | null => {
  if (error == null) return null;
  return (
    <Status.Summary
      role="alert"
      variant="error"
      level="small"
      message={error}
      className={className}
    />
  );
};
