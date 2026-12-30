// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { Channel as PChannel } from "@synnaxlabs/pluto";
import type { PropsWithChildren, ReactElement } from "react";

import { Channel } from "@/feature/channel";

const menu = Component.renderProp(Channel.ContextMenu);

export interface ContextProps extends PropsWithChildren<{}> {}

/** Gives the channel selects below it the menu that channels have elsewhere. */
export const Context = ({ children }: ContextProps): ReactElement => (
  <PChannel.MenuProvider value={menu}>{children}</PChannel.MenuProvider>
);
