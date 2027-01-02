// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useState } from "react";

/** @returns the last answer while the query for the next one is under way. */
export const useHeld = <T>(data: T | undefined): T | undefined => {
  const [held, setHeld] = useState(data);
  if (data !== undefined && data !== held) setHeld(data);
  return data ?? held;
};
