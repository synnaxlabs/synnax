// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration, schematic } from "@synnaxlabs/client";
import { type DataType, primitive } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { Channel } from "@/channel";
import type { KindProps } from "@/schematic/node/general/readout/Frame";
import { Name } from "@/schematic/node/general/readout/Name";
import { Number } from "@/schematic/node/general/readout/Number";
import { Text } from "@/schematic/node/general/readout/Text";
import type { NodeProps } from "@/schematic/node/spec";

const kindOf = (
  dataType: DataType | undefined,
  enumeration: enumeration.Key | undefined,
): FC<KindProps> => {
  if (dataType?.isVariable === true) return Text;
  return enumeration == null ? Number : Name;
};

/**
 * Symbol shows the latest sample of any channel. The data type of the channel picks
 * how: text shows as text, a number shows the name of its entry when the readout has an
 * enumeration, and any other number shows as a number.
 */
export const Symbol = (props: NodeProps<schematic.ReadoutNodeConfig>): ReactElement => {
  const { channel, enumeration } = props.config;
  const dataType = Channel.useResultDataType(
    primitive.isZero(channel) ? null : { key: channel },
  );
  const Kind = kindOf(dataType.data, enumeration);
  return (
    <Kind
      {...props}
      loading={dataType.variant === "loading"}
      unreadable={dataType.variant === "error"}
      deleted={Channel.isDeleted(dataType)}
    />
  );
};
