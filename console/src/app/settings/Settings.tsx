// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { GROUPS } from "@/app/settings/sections";
import { Page } from "@/platform/page";

export interface SettingsProps {
  /** Shows a back button above the sections. */
  back?: Page.Back;
}

export const Settings = ({ back }: SettingsProps): ReactElement => (
  <Page.Frame page="settings" name="Settings" groups={GROUPS} back={back} />
);
