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
import type { deep, net } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Address } from "@/platform/address";
import { zeroTransport } from "@/platform/tls/transport";

export interface AddressFieldProps extends Pick<Address.FieldProps, "urlPath"> {
  /** The path to the address in the form values. */
  path: deep.Path<net.Address>;
  /** The path to the transport in the form values. */
  transport: deep.Path<tls.Transport>;
  /** The default port of a connection without and with TLS. */
  ports: Record<tls.TransportType, number>;
  /** The URL scheme of a connection without and with TLS. */
  schemes: Record<tls.TransportType, string>;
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
}: AddressFieldProps): ReactElement => {
  const { set } = Form.useContext();
  const type = Form.useFieldValue(transport.type);
  const handleScheme = (scheme: string) => {
    const next = scheme === schemes.tls ? "tls" : "plaintext";
    // The same type keeps the certificates that the user picked.
    if (next !== type) set(transport, zeroTransport(next));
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
