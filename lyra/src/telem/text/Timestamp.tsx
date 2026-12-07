// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimestamp,
  Timestamp as XTimestamp,
  type TimestampFormat,
  type TimeZone,
} from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { Generic } from "@/generic";
import { Text } from "@/text";

export type TimestampProps<E extends Generic.ElementType = "p"> = Omit<
  Text.TextProps<E>,
  "children"
> & {
  children: CrudeTimestamp;
  format?: TimestampFormat;
  suppliedTimeZone?: TimeZone;
  displayTimeZone?: TimeZone;
};

export const Timestamp = <E extends Generic.ElementType = "p">({
  format = "dateTime",
  suppliedTimeZone = "UTC",
  displayTimeZone = "local",
  children,
  ...rest
}: TimestampProps<E>): ReactElement => (
  <Text.Text<E> {...(rest as Text.TextProps<E>)}>
    {new XTimestamp(children, suppliedTimeZone).toString(format, displayTimeZone)}
  </Text.Text>
);
