// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";

export interface IntegrationItemsProps {
  range: ranger.Range;
}

/**
 * Gives every range menu below it the items of the integrations, such as an upload of
 * the range.
 */
export const [IntegrationItemsProvider, useIntegrationItems] =
  context.create<Component.RenderProp<IntegrationItemsProps> | null>({
    defaultValue: null,
    displayName: "Range.IntegrationItemsContext",
  });
