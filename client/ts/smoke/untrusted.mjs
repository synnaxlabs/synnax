// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, Synnax } from "@synnaxlabs/client";
import { UntrustedCertificate } from "@synnaxlabs/freighter";

// run.sh sets SYNNAX_CLIENT_CA_CERT to a CA that did not sign the Core's certificate.
const client = new Synnax({
  host: process.env.SYNNAX_TEST_HOST ?? "localhost",
  port: Number(process.env.SYNNAX_TEST_PORT),
  username: "synnax",
  password: "seldon",
  retry: { maxRetries: 0 },
});
if (client.params.caCert == null)
  throw new Error("The client did not read SYNNAX_CLIENT_CA_CERT");
const err = await client.openStreamer([1]).then(
  () => new Error("The client trusted a certificate of another CA"),
  (e) => e,
);
await client.close();
// When the connection check fails before the request, the request gives its error as the
// cause.
const failure = DisconnectedError.matches(err) ? err.cause : err;
if (!UntrustedCertificate.matches(failure))
  throw new Error(`The stream failed with ${err}, not UntrustedCertificate`, {
    cause: err,
  });
