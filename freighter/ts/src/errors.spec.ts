// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { binary, errors, url } from "@synnaxlabs/x";
import { beforeAll, describe, expect, test } from "vitest";

import {
  EOF,
  HTTPClient,
  HTTPStatusError,
  Interrupted,
  KeyExchangeRefused,
  NoTLS,
  ReceiveOverflow,
  RequestTooLarge,
  RequiresTLS,
  StreamClosed,
  Timeout,
  Unreachable,
  UntrustedCertificate,
} from "@/index";

describe("errors", () => {
  // A transport registers the decoders of Freighter's errors.
  beforeAll(
    () =>
      new HTTPClient({
        endpoint: new url.URL({ host: "localhost", port: 1 }),
        codec: new binary.JSONCodec(),
      }),
  );

  test("an unreachable target that the wire sends counts as delivered", () => {
    const decoded = errors.decode(errors.encode(new Unreachable({ delivered: false })));
    expect(decoded).toBeInstanceOf(Unreachable);
    expect(decoded instanceof Unreachable && decoded.delivered).toBe(true);
  });

  test("an unreachable target counts as delivered by default", () => {
    expect(new Unreachable().delivered).toBe(true);
    expect(new Unreachable({ delivered: false }).delivered).toBe(false);
  });

  test.each([
    [new EOF(), "freighter.eof"],
    [new StreamClosed(), "freighter.stream_closed"],
    [new Unreachable(), "freighter.unreachable"],
    [new ReceiveOverflow("full"), "freighter.receive_overflow"],
    [new Timeout("no response"), "freighter.timeout"],
    [new UntrustedCertificate("not trusted"), "freighter.untrusted_certificate"],
    [new NoTLS("no TLS"), "freighter.no_tls"],
    [new KeyExchangeRefused("refused"), "freighter.key_exchange_refused"],
    [new RequiresTLS("uses TLS"), "freighter.requires_tls"],
    [new Interrupted("stopped"), "freighter.interrupted"],
  ])("encoding and decoding %s", (error, type) => {
    const encoded = errors.encode(error);
    expect(encoded).toMatchObject({ type, data: error.message });
    const decoded = errors.decode(encoded);
    expect(decoded).toBeInstanceOf(error.constructor);
    expect(decoded?.message).toEqual(error.message);
  });

  test.each([
    ["a client refusal", { size: 4_194_305, limit: 4_194_304 }],
    ["an HTTP 413", {}],
  ])(
    "encoding and decoding a request that is too large keeps %s",
    (_, sizes: { size?: number; limit?: number }) => {
      const error = new RequestTooLarge("[freighter] too large", sizes);
      const decoded = errors.decode(errors.encode(error));
      expect(decoded).toBeInstanceOf(RequestTooLarge);
      expect(decoded).toMatchObject({
        message: error.message,
        size: sizes.size,
        limit: sizes.limit,
      });
    },
  );

  test("encoding and decoding an HTTP status keeps the status and the message", () => {
    const error = new HTTPStatusError("[freighter] HTTP 502 from /x: Bad Gateway", 502);
    const decoded = errors.decode(errors.encode(error));
    expect(decoded).toBeInstanceOf(HTTPStatusError);
    expect(decoded).toMatchObject({ status: 502, message: error.message });
  });

  test("an Unreachable message ends with its hint", () => {
    expect(new Unreachable({ hint: "Check the cable" }).message).toEqual(
      "Unreachable. Check the cable",
    );
  });

  test("decoding an interrupted request from the Core", () => {
    const decoded = errors.decode({
      type: "freighter.interrupted",
      data: "[freighter] - server stopped during the request",
    });
    expect(decoded).toBeInstanceOf(Interrupted);
    expect(decoded?.message).toEqual("[freighter] - server stopped during the request");
  });
});
