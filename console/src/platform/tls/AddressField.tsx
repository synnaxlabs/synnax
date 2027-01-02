// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { tls } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Address } from "@/platform/address";
import { createTransport } from "@/platform/tls/transport";

export interface AddressFieldProps extends Pick<
  Address.FieldProps,
  "path" | "urlPath"
> {
  /** The path to the transport in the form values. */
  transport: deep.Path<tls.Transport>;
  /** The default port of a connection without and with TLS. */
  ports: Record<tls.TransportType, number>;
  /** The URL scheme of a connection without and with TLS. */
  schemes: Record<tls.TransportType, string>;
  /**
   * The ports that a pasted URL with no port sets, where the port of its scheme is not
   * the default port.
   */
  urlPorts?: Partial<Record<tls.TransportType, number>>;
}

/**
 * The address of a server that takes plain and TLS connections, each on its own default
 * port. A pasted URL also turns TLS on or off.
 */
export const AddressField = ({
  path,
  transport,
  ports,
  schemes,
  urlPath,
  urlPorts = {},
}: AddressFieldProps): ReactElement => {
  const { get, set } = Form.useContext();
  const type = Form.useFieldValue(transport.type);
  const handleScheme = (scheme: string) => {
    const next = scheme === schemes.tls ? "tls" : "plaintext";
    // The same type keeps the certificates that the user picked.
    if (next !== type) set(transport, createTransport(next));
    const port = urlPorts[next];
    if (port != null && get(path.port, { optional: true })?.value == null)
      set(path.port, port);
  };
  return (
    <Address.Field
      path={path}
      defaultPort={ports[type]}
      schemes={Object.values(schemes)}
      urlPath={urlPath}
      onScheme={handleScheme}
    />
  );
};
