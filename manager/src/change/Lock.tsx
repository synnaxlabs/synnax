// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/change/Lock.css";

import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { CSS } from "@/css";

/** Marks an action that the system asks an administrator to allow. */
export const Lock = (): ReactElement => (
  <Icon.Lock aria-label="Needs an administrator" className={CSS.BE("change", "lock")} />
);
