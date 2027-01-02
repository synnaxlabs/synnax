// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Input } from "@synnaxlabs/lyra/input";
import type { ReactElement } from "react";

import { ProxyReason } from "@/platform/core/ProxyReason";
import { CSS } from "@/platform/css";
import { Session } from "@/session";

/**
 * Says once for the whole list why the Console's TLS proxy did not start, and names the
 * first Core that needs it. Renders nothing when every Core can be reached without it.
 */
export const ProxyFailure = (): ReactElement | null => {
  const order = Session.Core.useSelectOrder();
  const cores = Session.Core.useSelectMany();
  const error = Session.Runtime.useTLSProxyError();
  const [first, ...others] = cores
    .filter((core) => Session.Core.proxyStatusOf(core, error) != null)
    .sort((a, b) => order.indexOf(a.key) - order.indexOf(b.key));
  const reason = Session.Core.useProxyReason(first);
  if (reason == null) return null;
  const more =
    others.length === 0
      ? ""
      : ` and ${others.length} more ${others.length === 1 ? "Core" : "Cores"}`;
  return (
    <Input.HelpText
      variant="error"
      flow
      className={CSS.BE("core-list", "proxy-failure")}
    >
      {`${first.name}${more}: `}
      <ProxyReason parts={reason} />
    </Input.HelpText>
  );
};
