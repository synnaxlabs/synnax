// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { strings } from "@synnaxlabs/x";
import { useEffect } from "react";

import { Core } from "@/core";
import { Native } from "@/native";

/**
 * Tells the person about each change that fails while no page in front shows it. A
 * dialog of the system shows plain text only, so the words have no backticks.
 */
export const useFailureAlert = (): void => {
  const { tell } = Native.useBridge();
  const { request } = Native.useCore();
  const message =
    request?.error == null ? undefined : Core.describeFailure(request.change);
  const detail = strings.completeSentence(request?.error ?? "").replaceAll("`", "");
  useEffect(() => {
    if (message != null) tell({ message, detail });
  }, [tell, message, detail]);
};
