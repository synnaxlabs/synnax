// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";
import { type ReactElement, useEffect } from "react";

import { type Reading, retrieveReport } from "@/feature/cluster/members";
import { Core } from "@/platform/core";
import { CoreLink } from "@/platform/core-link";

export interface ReaderProps {
  linkKey: link.Key;
  isConnected: boolean;
  /** Called with each new reading, or with null when there is none any more. */
  onChange: (key: link.Key, reading: Reading | null) => void;
}

interface ReportReaderProps extends Omit<ReaderProps, "isConnected"> {}

const ReportReader = ({ linkKey, onChange }: ReportReaderProps): null => {
  const { data, error } = Core.usePoll(retrieveReport);
  useEffect(() => onChange(linkKey, { report: data, error }), [data, error]);
  return null;
};

/**
 * Asks the Core that a link leads to about itself for as long as it is mounted. It
 * opens no client while the link is down, so a Core that is away costs nothing.
 */
export const Reader = ({
  linkKey,
  isConnected,
  onChange,
}: ReaderProps): ReactElement | null => {
  const { client, error } = CoreLink.useLinkedClient(linkKey, isConnected);
  useEffect(() => {
    if (client == null)
      onChange(linkKey, error == null ? null : { report: null, error });
  }, [client, error]);
  useEffect(() => () => onChange(linkKey, null), []);
  if (client == null) return null;
  return (
    <Synnax.ClientProvider client={client}>
      <ReportReader linkKey={linkKey} onChange={onChange} />
    </Synnax.ClientProvider>
  );
};
