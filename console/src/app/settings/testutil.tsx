// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { connection, Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { ComponentType } from "react";

import { Settings } from "@/app/settings";
import { Secret } from "@/feature/secret";
import { Tree } from "@/platform/tree";
import { createStatusConsoleWrapper, renderLazy } from "@/testutil";

/**
 * Renders the Settings tab with the Console providers, as the given client. The Console
 * reports the status as that of its connection.
 */
export const renderSettings = async (
  as: Synnax = createTestClient(),
  status?: connection.Status,
): Promise<{ wrapper: ComponentType }> => {
  const { Content } = Settings.TABS.settings;
  const { wrapper } = await createStatusConsoleWrapper({ client: as, status });
  await renderLazy(
    <Tree.Provider items={Secret.TREE_ITEMS}>
      <Content />
    </Tree.Provider>,
    { wrapper },
  );
  return { wrapper };
};
