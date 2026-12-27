// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { vis } from "@synnaxlabs/client";
import { primitive } from "@synnaxlabs/x";

import { Channel } from "@/channel";
import { Flux } from "@/flux";

/**
 * Kind is how a readout shows its channel. Text shows as text, a number shows the name
 * of its entry when the readout has an enumeration, and any other number shows as a
 * number.
 */
export type Kind = "number" | "text" | "name";

export interface UseKindReturn {
  kind: Kind;
  /** Set while the data type of the channel loads. The kind can still change. */
  loading: boolean;
  /** Set when the data type of the channel cannot be read. */
  unreadable: boolean;
  /** Set when the Core deleted the channel. */
  deleted: boolean;
}

/** @returns how a readout shows its channel. */
export const useKind = ({
  channel,
  enumeration,
}: Pick<vis.ReadoutConfig, "channel" | "enumeration">): UseKindReturn => {
  const dataType = Channel.useResultDataType(
    primitive.isZero(channel) ? null : { key: channel },
  );
  let kind: Kind = enumeration == null ? "number" : "name";
  if (dataType.data?.isVariable === true) kind = "text";
  return {
    kind,
    loading: dataType.variant === "loading",
    unreadable: dataType.variant === "error",
    deleted: Flux.isDeleted(dataType),
  };
};
