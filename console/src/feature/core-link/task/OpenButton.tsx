// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { url } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CoreLink } from "@/platform/core-link";
import { Session } from "@/session";

const consoleURL = ({ address, transport }: link.DialRoute): string => {
  const { host, port = CoreLink.DEFAULT_PORT } = address;
  const scheme = transport.type === "plaintext" ? "http" : "https";
  return `${scheme}://${url.formatAddress(host, port)}`;
};

/** Props for {@link OpenButton}. */
export interface OpenButtonProps {
  /** The link to the Core to open, with its status. */
  link: link.Link;
  /** The cluster key of that Core. */
  clusterKey: string;
}

/**
 * Opens the Core that gets the copy while its link is connected: here when this Console
 * has it in its list, or else in the browser, in the Console that it serves. A link
 * that the other Core opened holds no address of it, so it has no page to open.
 */
export const OpenButton = ({
  link: { name, route, status },
  clusterKey,
}: OpenButtonProps): ReactElement | null => {
  const core = Session.Core.useSelectByClusterKey(clusterKey);
  const dispatch = Session.useDispatch();
  if (status?.details.state !== "connected") return null;
  if (core != null)
    return (
      <Button.Button
        variant="outlined"
        onClick={() => dispatch(Session.Core.select(core.key))}
      >
        <Icon.Core />
        {`Open ${name}`}
      </Button.Button>
    );
  if (route.type !== "dial") return null;
  return (
    <Button.Button variant="outlined" href={consoleURL(route)} target="_blank">
      <Icon.LinkExternal />
      {`Open ${name}`}
    </Button.Button>
  );
};
