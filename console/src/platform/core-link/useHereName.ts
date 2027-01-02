// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Synnax } from "@synnaxlabs/pluto";
import { primitive } from "@synnaxlabs/x";

import { Session } from "@/session";

/** @returns the name of the Core that the Console is connected to. */
export const useHereName = (): string => {
  const { coreName } = Synnax.useConnectionStatus().details;
  const selected = Session.Core.useSelectSelected();
  return primitive.isNonZero(coreName) ? coreName : (selected?.name ?? "Core");
};
