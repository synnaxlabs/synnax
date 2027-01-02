// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { DataType, vis } from "@synnaxlabs/client";
import { primitive, unique } from "@synnaxlabs/x";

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

type Source = Pick<vis.ReadoutConfig, "channel" | "enumeration">;

const kindOf = ({ enumeration }: Source, dataType?: DataType): Kind => {
  if (dataType?.isVariable === true) return "text";
  return enumeration == null ? "number" : "name";
};

/** @returns how a readout shows its channel. */
export const useKind = (source: Source): UseKindReturn => {
  const { channel } = source;
  const dataType = Channel.useResultDataType(
    primitive.isZero(channel) ? null : { key: channel },
  );
  return {
    kind: kindOf(source, dataType.data),
    loading: dataType.variant === "loading",
    unreadable: dataType.variant === "error",
    deleted: Flux.isDeleted(dataType),
  };
};

/** @returns how each of several readouts shows its channel, in order. */
export const useKinds = (sources: Source[]): Kind[] => {
  const keys = unique.unique(
    sources.map(({ channel }) => channel).filter(primitive.isNonZero),
  );
  const { data } = Channel.useResultMultiple(
    keys.length === 0 ? null : { where: { key: { in: keys } } },
  );
  const dataTypes = new Map(data?.map(({ key, dataType }) => [key, dataType]));
  return sources.map((source) => kindOf(source, dataTypes.get(source.channel)));
};
