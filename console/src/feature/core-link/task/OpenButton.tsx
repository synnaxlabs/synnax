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
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Flux } from "@synnaxlabs/pluto";
import { deep, url } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { CopySchemas } from "@/feature/core-link/task/types";
import { CoreLink } from "@/platform/core-link";
import type { Task } from "@/platform/task";
import { Session } from "@/session";

const path = deep.path<Task.Values<CopySchemas>>();

const { useResult } = Flux.createRetrieve<link.RetrieveSingleParams, link.Link>({
  name: "Core",
  normalizeQuery: (query) => ({ includeStatus: true, ...query }),
  retrieve: async ({ client, query }) => await client.links.retrieve(query),
  onChange: ({ client, query }, handler) => client.links.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.links.watch(query).getCached(),
});

const consoleURL = ({ address, transport }: link.DialRoute): string => {
  const { host, port = CoreLink.DEFAULT_PORT } = address;
  const scheme = transport.type === "plaintext" ? "http" : "https";
  return `${scheme}://${url.formatAddress(host, port)}`;
};

/** Props for {@link OpenButton}. */
export interface OpenButtonProps {
  /** The cluster key of the Core to open. */
  clusterKey: string;
}

/**
 * Opens the Core that gets the copy while its link is connected: here when this Console
 * has it in its list, or else in the browser, in the Console that it serves. A link
 * that the other Core opened holds no address of it, so it has no page to open.
 */
export const OpenButton = ({ clusterKey }: OpenButtonProps): ReactElement | null => {
  const { data } = useResult({ key: Form.useFieldValue(path.config.link) });
  const core = Session.Core.useSelectByClusterKey(clusterKey);
  const dispatch = Session.useDispatch();
  if (data?.status?.details.connected !== true) return null;
  const { name, route } = data;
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
