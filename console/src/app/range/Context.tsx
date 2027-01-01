// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import type { PropsWithChildren, ReactElement } from "react";

import { Sift } from "@/feature/sift";
import { Range } from "@/platform/range";

const IntegrationItems = ({ range }: Range.IntegrationItemsProps): ReactElement => (
  <Sift.Range.UploadMenuItem rangeKey={range.key} rangeName={range.name} />
);

const integrationItems = Component.renderProp(IntegrationItems);

export interface ContextProps extends PropsWithChildren<{}> {}

/** Gives the range menus below it the items of the integrations. */
export const Context = ({ children }: ContextProps): ReactElement => (
  <Range.IntegrationItemsProvider value={integrationItems}>
    {children}
  </Range.IntegrationItemsProvider>
);
