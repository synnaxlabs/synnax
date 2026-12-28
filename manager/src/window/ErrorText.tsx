// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Card, Copy, Line } from "@/window/Card";

export interface ErrorTextProps {
  children: string;
}

/** The text of an error, for the person who can fix it. */
export const ErrorText = ({ children }: ErrorTextProps): ReactElement => (
  <Card>
    <Line label="Error" tools={<Copy name="error" text={children} />} />
    <Text.Text
      level="small"
      variant="code"
      color={10}
      overflow="wrap"
      className={CSS.BE("page", "error")}
    >
      {children}
    </Text.Text>
  </Card>
);
