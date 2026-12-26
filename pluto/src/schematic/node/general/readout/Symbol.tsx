// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { FC, ReactElement } from "react";

import type { KindProps } from "@/schematic/node/general/readout/Frame";
import { Name } from "@/schematic/node/general/readout/Name";
import { Number } from "@/schematic/node/general/readout/Number";
import { Text } from "@/schematic/node/general/readout/Text";
import type { NodeProps } from "@/schematic/node/spec";
import { Readout } from "@/vis/readout";

const KINDS: Record<Readout.Kind, FC<KindProps>> = {
  number: Number,
  text: Text,
  name: Name,
};

/** Symbol shows the latest sample of any channel. */
export const Symbol = (props: NodeProps<schematic.ReadoutNodeConfig>): ReactElement => {
  const { kind, ...state } = Readout.useKind(props.config);
  const Kind = KINDS[kind];
  return <Kind {...props} {...state} />;
};
