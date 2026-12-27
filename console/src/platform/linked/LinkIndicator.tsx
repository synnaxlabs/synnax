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

import { Session } from "@/session";

export interface LinkIndicatorProps {
  /** The key of a Core. */
  core: string;
}

/** Shows the state of the link to a Core, from any place in the window. */
export const LinkIndicator = ({ core }: LinkIndicatorProps): ReactElement => (
  <Status.Indicator variant={Session.Linked.useLink(core).variant} />
);
