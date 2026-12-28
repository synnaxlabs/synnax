// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Channel as PChannel } from "@synnaxlabs/pluto";
import { DataType } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";

// Sift stores only persisted channels, and no video.
const QUERY: PChannel.ListQuery = {
  where: {
    not: { dataType: { eq: DataType.VIDEO } },
    virtual: false,
    builtin: { eq: false },
  },
};

export interface FieldProps extends Omit<Channel.ChooserFieldProps, "query"> {}

/** Chooses the channels to send to Sift. */
export const Field = (props: FieldProps): ReactElement => (
  <Channel.ChooserField {...props} query={QUERY} />
);
