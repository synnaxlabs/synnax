// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/core/ProxyReason.css";

import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Session } from "@/session";

export interface ProxyReasonProps {
  /** The reason from `Session.Core.useProxyReason`. */
  parts: Session.Core.TextPart[];
}

/** Renders why the CNSA 2.0 proxy did not start, with its path and variable as code. */
export const ProxyReason = ({ parts }: ProxyReasonProps): ReactElement => (
  <span className={CSS.B("proxy-reason")}>
    {parts.map(({ text, code }, i) =>
      code === true ? <Text.Code key={i}>{text}</Text.Code> : text,
    )}
  </span>
);
