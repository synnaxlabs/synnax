// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { useEffect, useState } from "react";

const WAIT = TimeSpan.milliseconds(150);

/**
 * @returns true once the component has been mounted for a moment, so the pane of a
 * result that the user passes reads nothing.
 */
export const useSettled = (): boolean => {
  const [settled, setSettled] = useState(false);
  useEffect(() => {
    const timeout = setTimeout(() => setSettled(true), WAIT.milliseconds);
    return () => clearTimeout(timeout);
  }, []);
  return settled;
};
