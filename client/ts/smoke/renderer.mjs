// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Synnax, ValidationError } from "@synnaxlabs/client";

export { checkUnreachable } from "./unreachable.mjs";

const PEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n";

// Throws unless the client acts as it does in a browser: it rejects caCert with a
// ValidationError, and it does not read SYNNAX_CLIENT_CA_CERT, which the main process
// sets to a file that does not exist. With nodeIntegration, the renderer must see the
// variable, or the check proves nothing.
export const checkBrowser = async (nodeIntegration) => {
  const variable = globalThis.process?.env?.SYNNAX_CLIENT_CA_CERT;
  if (nodeIntegration && variable == null)
    throw new Error("The renderer cannot see SYNNAX_CLIENT_CA_CERT");
  let err;
  try {
    new Synnax({ host: "127.0.0.1", port: 9090, caCert: PEM });
  } catch (e) {
    err = e;
  }
  if (!ValidationError.matches(err))
    throw new Error(`caCert failed with ${err}, not a ValidationError`, { cause: err });
  const client = new Synnax({ host: "127.0.0.1", port: 9090 });
  try {
    if (client.params.caCert != null)
      throw new Error("The client read SYNNAX_CLIENT_CA_CERT");
  } finally {
    await client.close();
  }
};
