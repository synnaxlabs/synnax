// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Channel, LinePlot } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { Download } from "@/feature/lineplot/download";

interface ChannelMenuProps extends Channel.MenuProps {
  renderMenu: Channel.RenderMenu;
}

const ChannelMenu = ({ renderMenu, ...props }: ChannelMenuProps): ReactNode => {
  const download = Download.usePlot(LinePlot.useKey());
  return renderMenu({ ...props, onDownload: download });
};

/**
 * @returns the channel menu on a plot, which downloads a channel on the time that the
 * plot shows. Null when nothing above the plot provides a channel menu.
 */
export const useChannelMenu = (): Channel.RenderMenu | null => {
  const renderMenu = Channel.useMenu();
  if (renderMenu == null) return null;
  const renderChannelMenu = (props: Channel.MenuProps): ReactElement => (
    <ChannelMenu {...props} renderMenu={renderMenu} />
  );
  return renderChannelMenu;
};
