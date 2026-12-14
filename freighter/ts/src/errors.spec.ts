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
  Interrupted,
  KeyExchangeRefused,
  NoTLS,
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

  test("encoding and decoding freighter errors", () => {
    [
      new EOF(),
      new StreamClosed(),
      new Unreachable(),
      new Timeout("no response"),
      new UntrustedCertificate("not trusted"),
      new NoTLS("no TLS"),
      new KeyExchangeRefused("refused"),
      new RequiresTLS("uses TLS"),
      new Interrupted("stopped"),
    ].forEach((error) => {
      const encoded = errors.encode(error);
      expect(encoded.type.startsWith("freighter")).toBeTruthy();
      expect(encoded.data).toEqual(error.message);
      const decoded = errors.decode(encoded);
      expect(error.matches(decoded)).toBeTruthy();
      expect(decoded?.message).toEqual(error.message);
    });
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
