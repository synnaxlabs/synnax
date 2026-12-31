// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createServer, type RequestListener, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { gzipSync } from "node:zlib";

import { binary, type CrudeTimeSpan, sleep, TimeSpan, url, zod } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import * as z from "zod";

import {
  type Connector,
  defaultConnector,
  type FetchResponse,
  HTTPClient,
  HTTPStatusError,
  Interrupted,
  NoTLS,
  ReceiveOverflow,
  REQUEST_SIZE_LIMIT,
  RequestTooLarge,
  RequiresTLS,
  Timeout,
  unaryWithBreaker,
  Unreachable,
  UntrustedCertificate,
  viaTLSProxy,
} from "@/index";

const ENDPOINT = new url.URL({
  host: "127.0.0.1",
  protocol: "http",
  port: 8080,
  pathPrefix: "unary",
});

const client = new HTTPClient({ endpoint: ENDPOINT, codec: new binary.JSONCodec() });

const messageZ = z.object({
  id: z.number().optional(),
  message: z.string().optional(),
});

const paramsZ = z.object({ fileName: z.string(), project: z.string() });

const encodeJSON = (value: unknown): Uint8Array<ArrayBuffer> =>
  new TextEncoder().encode(JSON.stringify(value));

const answering = (status: number, statusText: string, body: unknown): HTTPClient =>
  new HTTPClient({
    endpoint: ENDPOINT,
    codec: new binary.JSONCodec(),
    connector: {
      fetch: async () => ({
        ok: false,
        status,
        statusText,
        body: null,
        arrayBuffer: async () =>
          typeof body === "string"
            ? new TextEncoder().encode(body).buffer
            : encodeJSON(body).buffer,
      }),
      dial: async () => {
        throw new Error("no dial");
      },
    },
  });

describe("http", () => {
  test.each([
    ["decoded refusal", 400, { type: "unknown", data: "refused" }, true],
    ["unreadable refusal", 400, {}, false],
    ["gateway error", 502, { type: "unknown", data: "refused" }, false],
    ["unreadable success", 200, { id: "invalid" }, false],
  ] as const)(
    "reports only a decoded response error after a %s",
    async (_, status, body, reported) => {
      const http = new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        connector: {
          ...defaultConnector(),
          fetch: async () => new Response(encodeJSON(body), { status }),
        },
      });
      const unary = unaryWithBreaker(http, { maxRetries: 0 });
      const onResponseError = vi.fn();
      const err = await unary
        .send("/echo", {}, messageZ, messageZ, undefined, onResponseError)
        .catch((e: unknown) => e);
      expect(err).toBeInstanceOf(Error);
      if (reported) {
        expect(onResponseError).toHaveBeenCalledTimes(1);
        expect(onResponseError.mock.calls[0]?.[0]).toBe(err);
      } else expect(onResponseError).not.toHaveBeenCalled();
    },
  );

  test("echo", async () => {
    const response = await client.send(
      "/echo",
      { id: 1, message: "hello" },
      messageZ,
      messageZ,
    );
    expect(response).toEqual({ id: 2, message: "hello" });
  });

  test("not found", async () => {
    const send = client.send("/not-found", {}, messageZ, messageZ);
    await expect(send).rejects.toThrow("Not Found");
    await expect(send).rejects.toMatchObject({ status: 404 });
  });

  test("keeps the service error of HTTP 400", async () => {
    const c = answering(400, "Bad Request", {
      type: "freighter.interrupted",
      data: "stopped",
    });
    await expect(c.send("/echo", {}, messageZ, messageZ)).rejects.toBeInstanceOf(
      Interrupted,
    );
  });

  describe("an HTTP status with no error that the client decodes", () => {
    test.each(["", "<html>Bad Request</html>", "{", { message: "Invalid input" }])(
      "keeps HTTP 400 and the decode error for %j",
      async (body) => {
        const c = answering(400, "Bad Request", body);
        const err = await c
          .upload("/echo", encodeJSON({}), { encoding: "JSON" }, messageZ)
          .catch((e: unknown) => e);
        expect(err).toBeInstanceOf(HTTPStatusError);
        expect(err).toMatchObject({ status: 400, cause: expect.any(Error) });
      },
    );

    test.each([
      [500, "Internal Server Error", {}],
      [400, "Bad Request", { type: "nil", data: "" }],
    ])("throws an HTTPStatusError for HTTP %d", async (status, statusText, body) => {
      const c = answering(status, statusText, body);
      for (const send of [
        () => c.send("/echo", {}, messageZ, messageZ),
        () => c.upload("/echo", encodeJSON({}), { encoding: "JSON" }, messageZ),
      ]) {
        const err = await send().catch((e: unknown) => e);
        expect(err).toBeInstanceOf(HTTPStatusError);
        expect(err).toMatchObject({
          status,
          message: `[freighter] HTTP ${status} from ${ENDPOINT.child("/echo").toString()}: ${statusText}`,
        });
      }
    });
  });

  describe("a request larger than the target takes", () => {
    // counting returns a client of the test server that lists the target of each
    // fetch.
    const counting = (): { c: HTTPClient; fetched: string[] } => {
      const base = defaultConnector();
      const fetched: string[] = [];
      const connector: Connector = {
        fetch: async (target, init) => {
          fetched.push(target);
          return await base.fetch(target, init);
        },
        dial: async () => {
          throw new Error("no dial");
        },
      };
      const c = new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        connector,
      });
      return { c, fetched };
    };

    // padded returns the message whose JSON body has size bytes.
    const padded = (size: number): string => {
      const empty = new binary.JSONCodec().encode({ id: 1, message: "" }).byteLength;
      return "a".repeat(size - empty);
    };

    test("sends a body of exactly REQUEST_SIZE_LIMIT bytes", async () => {
      const { c, fetched } = counting();
      const message = padded(REQUEST_SIZE_LIMIT);
      const body = encodeJSON({ id: 1, message });
      expect(body.byteLength).toEqual(REQUEST_SIZE_LIMIT);
      expect(await c.send("/echo", { id: 1, message }, messageZ, messageZ)).toEqual({
        id: 2,
        message,
      });
      expect(await c.upload("/echo", body, { encoding: "JSON" }, messageZ)).toEqual({
        id: 2,
        message,
      });
      expect(fetched).toHaveLength(2);
    });

    test("refuses a body one byte larger before it sends it", async () => {
      const { c, fetched } = counting();
      const size = REQUEST_SIZE_LIMIT + 1;
      const message = padded(size);
      const body = encodeJSON({ id: 1, message });
      expect(body.byteLength).toEqual(size);
      for (const send of [
        () => c.send("/echo", { id: 1, message }, messageZ, messageZ),
        () => c.upload("/echo", body, { encoding: "JSON" }, messageZ),
        () => c.upload("/echo", new Blob([body]), { encoding: "JSON" }, messageZ),
      ]) {
        const err = await send().catch((e: unknown) => e);
        expect(err).toBeInstanceOf(RequestTooLarge);
        expect(err).toMatchObject({
          size,
          limit: REQUEST_SIZE_LIMIT,
          message:
            `[freighter] the request to ${ENDPOINT.child("/echo").toString()} has ` +
            `${size} bytes, and the client sends at most ${REQUEST_SIZE_LIMIT}`,
        });
      }
      expect(fetched).toEqual([]);
    });

    describe("checkSize", () => {
      test("allows a body of exactly REQUEST_SIZE_LIMIT bytes and sends nothing", () => {
        const { c, fetched } = counting();
        const message = padded(REQUEST_SIZE_LIMIT);
        expect(() => c.checkSize("/echo", { id: 1, message }, messageZ)).not.toThrow();
        expect(fetched).toEqual([]);
      });

      test.each([
        ["one byte larger", padded(REQUEST_SIZE_LIMIT + 1)],
        ["larger only in bytes", "\u20ac".repeat(REQUEST_SIZE_LIMIT / 3)],
      ])("refuses a body that is %s", (_, message) => {
        const { c } = counting();
        expect(() => c.checkSize("/echo", { id: 1, message }, messageZ)).toThrow(
          RequestTooLarge,
        );
      });

      test("adds up the parts of a nested body", () => {
        const { c } = counting();
        const partsZ = z.object({ parts: z.record(z.string(), messageZ).array() });
        const part = { a: { message: "a".repeat(1000) }, b: { message: undefined } };
        const partsOf = (n: number) => ({
          parts: Array.from({ length: n }, () => part),
        });
        expect(() => c.checkSize("/echo", partsOf(4000), partsZ)).not.toThrow();
        expect(() => c.checkSize("/echo", partsOf(4200), partsZ)).toThrow(
          RequestTooLarge,
        );
      });

      test("does not encode a small body", () => {
        const codec = new binary.JSONCodec();
        const encode = vi.spyOn(codec, "encode");
        const c = new HTTPClient({ endpoint: ENDPOINT, codec });
        c.checkSize("/echo", { id: 1, message: "hello" }, messageZ);
        expect(encode).not.toHaveBeenCalled();
      });

      test("takes the limit of the target", async () => {
        const c = new HTTPClient({
          endpoint: ENDPOINT,
          codec: new binary.JSONCodec(),
          sizeLimit: (target) => (target === "/large" ? 100 : 50),
        });
        const req = { id: 1, message: padded(100) };
        expect(() => c.checkSize("/large", req, messageZ)).not.toThrow();
        expect(() => c.checkSize("/echo", req, messageZ)).toThrow(RequestTooLarge);
        await expect(c.send("/echo", req, messageZ, messageZ)).rejects.toMatchObject({
          size: 100,
          limit: 50,
        });
        const body = encodeJSON(req);
        const upload = async (target: string) =>
          await c.upload(target, body, { encoding: "JSON" }, messageZ);
        await expect(upload("/echo")).rejects.toMatchObject({ size: 100, limit: 50 });
        // The test server has no such route, so the body went out.
        await expect(upload("/large")).rejects.not.toBeInstanceOf(RequestTooLarge);
        const larger = { id: 1, message: padded(101) };
        expect(() => c.checkSize("/large", larger, messageZ)).toThrow(RequestTooLarge);
      });

      test("waits for the limits before it refuses a body", async () => {
        let limit = 50;
        const sizeLimitReady = vi.fn(async () => {
          limit = 100;
        });
        const c = new HTTPClient({
          endpoint: ENDPOINT,
          codec: new binary.JSONCodec(),
          sizeLimit: () => limit,
          sizeLimitReady,
        });
        const upload = async (size: number) =>
          await c.upload(
            "/echo",
            encodeJSON({ id: 1, message: padded(size) }),
            { encoding: "JSON" },
            messageZ,
          );
        await upload(50);
        expect(sizeLimitReady).not.toHaveBeenCalled();
        await upload(100);
        expect(sizeLimitReady).toHaveBeenCalledTimes(1);
        await expect(upload(101)).rejects.toMatchObject({ size: 101, limit: 100 });
      });

      test("fails with the reason that the limits did not arrive", async () => {
        const c = new HTTPClient({
          endpoint: ENDPOINT,
          codec: new binary.JSONCodec(),
          sizeLimit: () => 50,
          sizeLimitReady: async () => {
            throw new Error("no answer");
          },
        });
        const req = { id: 1, message: padded(100) };
        await expect(c.send("/echo", req, messageZ, messageZ)).rejects.toThrow(
          "no answer",
        );
      });

      test("checks through the breaker", () => {
        const { c } = counting();
        const unary = unaryWithBreaker(c, { maxRetries: 0 });
        const message = padded(REQUEST_SIZE_LIMIT + 1);
        expect(() => unary.checkSize?.("/echo", { id: 1, message }, messageZ)).toThrow(
          RequestTooLarge,
        );
      });
    });

    test.each([
      ["no error", {}],
      ["an error", { type: "freighter.eof", data: "too big" }],
    ])(
      "throws a RequestTooLarge with no sizes for HTTP 413 that holds %s",
      async (_, body) => {
        const c = answering(413, "Request Entity Too Large", body);
        for (const send of [
          () => c.send("/echo", {}, messageZ, messageZ),
          () => c.upload("/echo", encodeJSON({}), { encoding: "JSON" }, messageZ),
        ]) {
          const err = await send().catch((e: unknown) => e);
          expect(err).toBeInstanceOf(RequestTooLarge);
          expect(err).toMatchObject({
            size: undefined,
            limit: undefined,
            message:
              `[freighter] ${ENDPOINT.child("/echo").toString()} refused the request ` +
              "as too large: HTTP 413",
          });
        }
      },
    );
  });

  test("response parse failures name the target", async () => {
    const mismatchedZ = z.object({ id: z.string() });
    await expect(
      client.send("/echo", { id: 1, message: "hello" }, messageZ, mismatchedZ),
    ).rejects.toThrow("Failed to parse /echo response");
  });

  test("request params", async () => {
    const c = new HTTPClient({ endpoint: ENDPOINT, codec: new binary.JSONCodec() });
    const response = await c.send("/middlewareCheck", {}, messageZ, messageZ, {
      Test: "test",
    });
    expect(response.message).toEqual("");
  });

  test("request params missing", async () => {
    const c = new HTTPClient({ endpoint: ENDPOINT, codec: new binary.JSONCodec() });
    await expect(c.send("/middlewareCheck", {}, messageZ, messageZ)).rejects.toThrow();
  });

  test("middleware", async () => {
    client.use(async (md, next) => {
      md.params.Test = "test";
      return await next(md);
    });
    const response = await client.send("/middlewareCheck", {}, messageZ, messageZ);
    expect(response.message).toEqual("");
  });

  test("unreachable", async () => {
    const c = new HTTPClient({
      endpoint: new url.URL({
        host: "127.0.0.1",
        protocol: "http",
        port: 9999,
        pathPrefix: "unary",
      }),
      codec: new binary.JSONCodec(),
    });
    const send = c.send("/unreachable", {}, messageZ, messageZ);
    await expect(send).rejects.toThrow(Unreachable);
    await expect(send).rejects.toThrow("Unreachable");
  });

  describe("node fetch errors", () => {
    const failWith = (code: string): Promise<unknown> =>
      new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        secure: true,
        connector: {
          fetch: async () => {
            const cause = Object.assign(new Error(code), { code });
            throw new TypeError("fetch failed", { cause });
          },
          dial: async () => {
            throw new Error("unused");
          },
        },
      }).send("/echo", {}, messageZ, messageZ);

    test.each(["ERR_SSL_WRONG_VERSION_NUMBER", "ERR_SSL_PACKET_LENGTH_TOO_LONG"])(
      "throws no TLS for %s",
      async (code) => {
        await expect(failWith(code)).rejects.toThrow(NoTLS);
        await expect(failWith(code)).rejects.toThrow(
          "https://127.0.0.1:8080/unary/echo does not use TLS",
        );
      },
    );

    test.each([
      ["UNABLE_TO_VERIFY_LEAF_SIGNATURE", "issuer", "is not trusted"],
      ["CERT_HAS_EXPIRED", "expired", "has expired"],
      ["CERT_NOT_YET_VALID", "not_yet_valid", "is not valid yet"],
      ["ERR_TLS_CERT_ALTNAME_INVALID", "hostname", "is not valid for 127.0.0.1"],
    ])("names the certificate problem of %s", async (code, problem, text) => {
      const err = await failWith(code).catch((e: unknown) => e);
      expect(UntrustedCertificate.matches(err)).toBe(true);
      expect(err).toMatchObject({
        problem,
        message: `The certificate of https://127.0.0.1:8080/unary/echo ${text}`,
      });
    });

    test("throws RequiresTLS for a certificate error without TLS", async () => {
      const cause = Object.assign(new Error("self-signed certificate"), {
        code: "DEPTH_ZERO_SELF_SIGNED_CERT",
      });
      const err = await new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        connector: {
          fetch: async () => {
            throw new TypeError("fetch failed", { cause });
          },
          dial: async () => {
            throw new Error("unused");
          },
        },
      })
        .send("/echo", {}, messageZ, messageZ)
        .catch((e: unknown) => e);
      expect(RequiresTLS.matches(err)).toBe(true);
      expect(err).toHaveProperty(
        "message",
        "http://127.0.0.1:8080/unary/echo uses TLS",
      );
      expect(UntrustedCertificate.matches((err as Error).cause)).toBe(true);
    });

    test.each(["ECONNREFUSED", "ECONNRESET", "ETIMEDOUT"])(
      "throws unreachable for %s",
      async (code) => {
        await expect(failWith(code)).rejects.toThrow(Unreachable);
      },
    );

    test.each(["ECONNREFUSED", "UND_ERR_CONNECT_TIMEOUT"])(
      "marks %s as not delivered",
      async (code) => {
        await expect(failWith(code)).rejects.toHaveProperty("delivered", false);
      },
    );

    test.each(["ECONNRESET", "ETIMEDOUT", "EPIPE", "UND_ERR_SOCKET"])(
      "marks %s as possibly delivered",
      async (code) => {
        await expect(failWith(code)).rejects.toHaveProperty("delivered", true);
      },
    );
  });

  describe("proxy tunnel failures", () => {
    test.each(["502", "503", "504"])(
      "marks a proxy that answers %s as not delivered",
      async (status) => {
        const err = await new HTTPClient({
          endpoint: ENDPOINT,
          codec: new binary.JSONCodec(),
          secure: true,
          connector: {
            fetch: async () => {
              const cause = new Error(
                `Proxy response (${status}) !== 200 when HTTP Tunneling`,
              );
              throw new TypeError("fetch failed", { cause });
            },
            dial: async () => {
              throw new Error("unused");
            },
          },
        })
          .send("/echo", {}, messageZ, messageZ)
          .catch((e: unknown) => e);
        expect(err).toBeInstanceOf(Unreachable);
        expect(err).toHaveProperty("delivered", false);
      },
    );
  });

  describe("deno fetch errors", () => {
    const failWith = (cause: string): Promise<unknown> =>
      new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        secure: cause.includes("https://"),
        connector: {
          fetch: async () => {
            throw new TypeError("fetch failed", { cause: new Error(cause) });
          },
          dial: async () => {
            throw new Error("unused");
          },
        },
      }).send("/echo", {}, messageZ, messageZ);

    test("throws unreachable for a refused connection", async () => {
      await expect(
        failWith(
          "error sending request for url (http://127.0.0.1:9311/x): client error " +
            "(Connect): tcp connect error: Connection refused (os error 61)",
        ),
      ).rejects.toThrow(Unreachable);
    });

    test("marks a refused connection as not delivered", async () => {
      await expect(
        failWith(
          "error sending request for url (http://127.0.0.1:9311/x): client error " +
            "(Connect): tcp connect error: Connection refused (os error 61)",
        ),
      ).rejects.toHaveProperty("delivered", false);
    });

    test("throws an untrusted certificate for an unknown issuer", async () => {
      await expect(
        failWith(
          "error sending request for url (https://127.0.0.1:9312/x): client error " +
            "(Connect): invalid peer certificate: UnknownIssuer",
        ),
      ).rejects.toThrow(UntrustedCertificate);
    });

    test.each([
      ["certificate expired: verification time 1797366715 (UNIX)", "expired"],
      ["certificate not valid yet: verification time 1797366715", "not_yet_valid"],
      ['certificate not valid for name "127.0.0.1"', "hostname"],
    ])("names the certificate problem of %s", async (message, problem) => {
      const err = await failWith(
        "error sending request for url (https://127.0.0.1:9312/x): client error " +
          `(Connect): invalid peer certificate: ${message}`,
      ).catch((e: unknown) => e);
      expect(UntrustedCertificate.matches(err)).toBe(true);
      expect(err).toHaveProperty("problem", problem);
    });

    test("does not throw unreachable for a TLS failure", async () => {
      const err = await failWith(
        "error sending request for url (https://127.0.0.1:9312/x): client error " +
          "(Connect): received corrupt message of type InvalidContentType",
      ).catch((e: unknown) => e);
      expect(Unreachable.matches(err)).toBe(false);
      expect(err).toBeInstanceOf(TypeError);
    });
  });

  describe("browser fetch failures", () => {
    const browserFailure = (): TypeError => new TypeError("Failed to fetch");

    const PLAIN = "Unreachable. The server may be down, or it may use TLS.";

    const sendWith = (
      fetch: Connector["fetch"],
      secure: boolean,
      host: string = ENDPOINT.host,
    ): Promise<unknown> =>
      new HTTPClient({
        endpoint: ENDPOINT.replace({ host }),
        codec: new binary.JSONCodec(),
        secure,
        connector: {
          fetch,
          dial: async () => {
            throw new Error("unused");
          },
        },
      })
        .send("/echo", {}, messageZ, messageZ)
        .catch((e: unknown) => e);

    test("name a certificate and a target without TLS as causes with TLS", async () => {
      const err = await sendWith(async () => {
        throw browserFailure();
      }, true);
      expect(Unreachable.matches(err)).toBe(true);
      expect(err).toHaveProperty(
        "message",
        "Unreachable. The server may be down, may not use TLS, or the browser may not " +
          "trust its certificate.",
      );
    });

    test.each([
      ["React Native", new TypeError("Network request failed")],
      ["Expo", new Error("fetch failed: Could not connect to the server.")],
    ])("cast the failure of %s to Unreachable", async (_, failure) => {
      const err = await sendWith(async () => {
        throw failure;
      }, false);
      expect(Unreachable.matches(err)).toBe(true);
      expect(err).toHaveProperty("message", PLAIN);
    });

    test("throw a timeout with the raw failure, and send no probe", async () => {
      const failure = browserFailure();
      const targets: string[] = [];
      const c = new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        timeout: TimeSpan.milliseconds(20),
        connector: {
          fetch: async (target, { signal }) => {
            targets.push(target);
            return await new Promise((_, reject) =>
              signal?.addEventListener("abort", () => reject(failure)),
            );
          },
          dial: async () => await Promise.reject(new Error("not used")),
        },
      });
      const err = await c
        .send("/echo", {}, messageZ, messageZ)
        .catch((e: unknown) => e);
      expect(Timeout.matches(err)).toBe(true);
      expect(err).toHaveProperty("cause", failure);
      expect(targets).toEqual([ENDPOINT.child("/echo").toString()]);
    });

    test("mark the request as possibly delivered", async () => {
      const err = await sendWith(async () => {
        throw browserFailure();
      }, false);
      expect(err).toHaveProperty("delivered", true);
    });

    test("name a target with TLS as a cause without TLS", async () => {
      const err = await sendWith(async () => {
        throw browserFailure();
      }, false);
      expect(Unreachable.matches(err)).toBe(true);
      expect(err).toHaveProperty("message", PLAIN);
    });

    describe("when probes find the TLS setting of the target", () => {
      const CERTIFICATE =
        "Unreachable. The server may be down, may not use TLS, or the browser may " +
        "not trust its certificate.";

      const respond = (type: string, status: number): FetchResponse => ({
        ok: status === 200,
        status,
        statusText: "",
        type,
        body: null,
        arrayBuffer: async () => new ArrayBuffer(0),
      });

      interface Core {
        // The Core uses TLS, so it redirects a request without TLS.
        tls: boolean;
        // The browser trusts the certificate of the Core.
        trusted?: boolean;
        // The redirect has a CORS header, as from a Core with this change.
        corsRedirect?: boolean;
        // The status that a Core without TLS, or a TLS front end, gives plain HTTP.
        plainStatus?: number;
        // The probe with TLS times out instead of failing at once.
        slow?: boolean;
      }

      let probes: string[] = [];
      beforeEach(() => {
        probes = [];
      });

      // Fails the request, as a browser does, and answers each probe as a browser that
      // talks to the Core would.
      const browserTo =
        ({
          tls,
          trusted = false,
          corsRedirect = true,
          plainStatus = 200,
          slow = false,
        }: Core): Connector["fetch"] =>
        async (target, init) => {
          if (init.method !== "GET") throw browserFailure();
          probes.push(`${target} ${init.mode ?? "cors"} ${init.redirect ?? "follow"}`);
          const secure = target.startsWith("https");
          if (secure && slow)
            throw new DOMException("signal timed out", "TimeoutError");
          if (secure && tls && trusted) return respond("opaque", 0);
          if (secure) throw browserFailure();
          if (!tls) return respond("cors", plainStatus);
          if (corsRedirect) return respond("opaqueredirect", 0);
          throw browserFailure();
        };

      test("throw RequiresTLS without TLS for a Core with a trusted certificate", async () => {
        const err = await sendWith(browserTo({ tls: true, trusted: true }), false);
        expect(RequiresTLS.matches(err)).toBe(true);
        expect(err).toHaveProperty(
          "message",
          "http://127.0.0.1:8080/unary/echo uses TLS",
        );
        expect(err).toHaveProperty("cause", browserFailure());
        expect(probes).toEqual([
          "http://127.0.0.1:8080 cors manual",
          "https://127.0.0.1:8080 no-cors follow",
        ]);
      });

      test("throw RequiresTLS caused by an untrusted certificate without TLS", async () => {
        const err = await sendWith(browserTo({ tls: true }), false);
        expect(RequiresTLS.matches(err)).toBe(true);
        expect(err).toHaveProperty(
          "message",
          "http://127.0.0.1:8080/unary/echo uses TLS",
        );
        expect(UntrustedCertificate.matches((err as Error).cause)).toBe(true);
        expect(err).toHaveProperty(
          "cause.message",
          "The certificate of https://127.0.0.1:8080/unary/echo is not trusted",
        );
      });

      test("name TLS as a cause when a redirect has no CORS header", async () => {
        const err = await sendWith(
          browserTo({ tls: true, corsRedirect: false }),
          false,
        );
        expect(err).toHaveProperty("message", PLAIN);
      });

      test("throw NoTLS with TLS for a Core without TLS", async () => {
        const err = await sendWith(browserTo({ tls: false }), true);
        expect(NoTLS.matches(err)).toBe(true);
        expect(err).toHaveProperty(
          "message",
          "https://127.0.0.1:8080/unary/echo does not use TLS",
        );
        expect(probes).toEqual([
          "http://127.0.0.1:8080 cors manual",
          "https://127.0.0.1:8080 no-cors follow",
        ]);
      });

      test("throw UntrustedCertificate with TLS for an untrusted certificate", async () => {
        const err = await sendWith(browserTo({ tls: true }), true);
        expect(UntrustedCertificate.matches(err)).toBe(true);
        expect(err).toHaveProperty(
          "message",
          "The certificate of https://127.0.0.1:8080/unary/echo is not trusted",
        );
      });

      test("name all causes with TLS for a trusted Core that failed once", async () => {
        const err = await sendWith(browserTo({ tls: true, trusted: true }), true);
        expect(err).toHaveProperty("message", CERTIFICATE);
      });

      test("name all causes with TLS for a plain HTTP error", async () => {
        const err = await sendWith(browserTo({ tls: false, plainStatus: 400 }), true);
        expect(err).toHaveProperty("message", CERTIFICATE);
      });

      test("name all causes with TLS when the probe with TLS times out", async () => {
        const err = await sendWith(browserTo({ tls: true, slow: true }), true);
        expect(err).toHaveProperty("message", CERTIFICATE);
      });

      test("not name the certificate without TLS when the probe with TLS times out", async () => {
        const err = await sendWith(browserTo({ tls: true, slow: true }), false);
        expect(RequiresTLS.matches(err)).toBe(true);
        expect(err).toHaveProperty("cause", browserFailure());
      });

      test("name all causes with TLS when a redirect has no CORS header", async () => {
        const err = await sendWith(browserTo({ tls: true, corsRedirect: false }), true);
        expect(err).toHaveProperty("message", CERTIFICATE);
      });

      test("send no probe through a TLS proxy", async () => {
        const fetch = browserTo({ tls: false });
        const err = await new HTTPClient({
          endpoint: ENDPOINT,
          codec: new binary.JSONCodec(),
          secure: true,
          connector: viaTLSProxy("http://127.0.0.1:5000/secret", {
            fetch,
            dial: async () => {
              throw new Error("unused");
            },
          }),
        })
          .send("/echo", {}, messageZ, messageZ)
          .catch((e: unknown) => e);
        expect(Unreachable.matches(err)).toBe(true);
        expect(probes).toEqual([]);
      });
    });

    describe("from a page over HTTPS", () => {
      beforeEach(() => vi.stubGlobal("location", { protocol: "https:" }));
      afterEach(() => vi.unstubAllGlobals());

      const reject = async () => {
        throw browserFailure();
      };

      test("name mixed content for a remote host without TLS", async () => {
        const err = await sendWith(reject, false, "core.example.com");
        expect(Unreachable.matches(err)).toBe(true);
        expect(err).toHaveProperty(
          "message",
          "Unreachable. The page uses HTTPS, so the browser may block a connection " +
            "without TLS. Connect with TLS, or load the page over HTTP.",
        );
      });

      test.each(["localhost", "127.0.0.1", "::1", "[::1]", "core.localhost"])(
        "do not name mixed content for the loopback host %s",
        async (host) => {
          const err = await sendWith(reject, false, host);
          expect(err).toHaveProperty("message", PLAIN);
        },
      );

      test("name a certificate, not mixed content, with TLS", async () => {
        const err = await sendWith(reject, true, "core.example.com");
        expect(err).toHaveProperty("message", expect.stringContaining("certificate"));
      });
    });

    test("do not name mixed content from a page over HTTP", async () => {
      vi.stubGlobal("location", { protocol: "http:" });
      try {
        const err = await sendWith(
          async () => {
            throw browserFailure();
          },
          false,
          "core.example.com",
        );
        expect(err).toHaveProperty("message", PLAIN);
      } finally {
        vi.unstubAllGlobals();
      }
    });

    test("do not name a certificate while the body is read", async () => {
      let sends = 0;
      const err = await sendWith(
        async () => ({
          ok: true,
          status: 200,
          statusText: "OK",
          body: null,
          arrayBuffer: async () => {
            sends++;
            throw browserFailure();
          },
        }),
        true,
      );
      expect(Unreachable.matches(err)).toBe(true);
      expect(err).toHaveProperty("message", "Unreachable");
      expect(sends).toBe(1);
    });
  });

  test("keeps the runtime error for another certificate failure", async () => {
    const cause = Object.assign(new Error("certificate revoked"), {
      code: "CERT_REVOKED",
    });
    const err = await new HTTPClient({
      endpoint: ENDPOINT,
      codec: new binary.JSONCodec(),
      connector: {
        fetch: async () => {
          throw new TypeError("fetch failed", { cause });
        },
        dial: async () => {
          throw new Error("unused");
        },
      },
    })
      .send("/echo", {}, messageZ, messageZ)
      .catch((e: unknown) => e);
    expect(UntrustedCertificate.matches(err)).toBe(false);
    expect(err).toBeInstanceOf(TypeError);
  });

  describe("GOAWAY refusals", () => {
    const refusal = (): TypeError => {
      const cause = Object.assign(
        new Error('HTTP/2: "GOAWAY" frame received with code 0'),
        { code: "UND_ERR_INFO" },
      );
      return new TypeError("fetch failed", { cause });
    };

    const refusingClient = (refusals: number) => {
      const bodies: unknown[] = [];
      const c = new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        connector: {
          fetch: async (target, init) => {
            bodies.push(init.body);
            if (bodies.length <= refusals) throw refusal();
            return await fetch(target, init);
          },
          dial: async () => await Promise.reject(new Error("not used")),
        },
      });
      return { c, bodies };
    };

    test("should send a refused request again", async () => {
      const { c, bodies } = refusingClient(1);
      const res = await c.send("/echo", { id: 1, message: "hi" }, messageZ, messageZ);
      expect(res).toEqual({ id: 2, message: "hi" });
      expect(bodies).toHaveLength(2);
      expect(bodies[1]).toBe(bodies[0]);
    });

    test("should send a refused request again only once", async () => {
      const { c, bodies } = refusingClient(2);
      const err = await c
        .send("/echo", { id: 1 }, messageZ, messageZ)
        .catch((e: unknown) => e);
      expect(err).toBeInstanceOf(TypeError);
      expect(bodies).toHaveLength(2);
    });

    test("should not send a refused stream upload again", async () => {
      const { c, bodies } = refusingClient(1);
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(encodeJSON({ id: 1 }));
          controller.close();
        },
      });
      await expect(
        c.upload("/echo", body, { encoding: "JSON" }, messageZ),
      ).rejects.toThrow(TypeError);
      expect(bodies).toHaveLength(1);
    });

    test("should not send a request again for a GOAWAY with an error", async () => {
      const cause = Object.assign(
        new Error('HTTP/2: "GOAWAY" frame received with code 2'),
        { code: "UND_ERR_SOCKET" },
      );
      let calls = 0;
      const c = new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        connector: {
          fetch: async () => {
            calls++;
            throw new TypeError("fetch failed", { cause });
          },
          dial: async () => await Promise.reject(new Error("not used")),
        },
      });
      await expect(c.send("/echo", {}, messageZ, messageZ)).rejects.toThrow(
        Unreachable,
      );
      expect(calls).toBe(1);
    });
  });

  describe("timeout", () => {
    let server: Server;

    const serve = async (
      handler: RequestListener,
      timeout: CrudeTimeSpan = TimeSpan.milliseconds(50),
    ): Promise<HTTPClient> => {
      server = createServer(handler);
      await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
      const { port } = server.address() as AddressInfo;
      return new HTTPClient({
        endpoint: new url.URL({ host: "127.0.0.1", port }),
        codec: new binary.JSONCodec(),
        timeout,
      });
    };

    afterEach(async () => {
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
    });

    test("rejects a send that the server never answers", async () => {
      const c = await serve(() => {});
      await expect(c.send("/stall", {}, messageZ, messageZ)).rejects.toThrow(
        /^\[freighter\] no response from http:\/\/127\.0\.0\.1:\d+\/stall within 50ms$/,
      );
    });

    test("throws a timeout that the breaker does not retry", async () => {
      const c = await serve(() => {});
      const send = vi.spyOn(c, "send");
      const unary = unaryWithBreaker(c, {
        maxRetries: 2,
        baseInterval: TimeSpan.milliseconds(1),
      });
      const err = await unary
        .send("/stall", {}, messageZ, messageZ)
        .catch((e: unknown) => e);
      expect(Timeout.matches(err)).toBe(true);
      expect(Unreachable.matches(err)).toBe(false);
      expect((err as Error).cause).toMatchObject({ name: "TimeoutError" });
      expect(send).toHaveBeenCalledTimes(1);
    });

    test("fetches in the same tick when the connector has no setup", async () => {
      const order: string[] = [];
      const connector: Connector = {
        fetch: async () => {
          order.push("fetch");
          return {
            ok: true,
            status: 200,
            statusText: "OK",
            body: null,
            arrayBuffer: async () => new TextEncoder().encode("{}").buffer,
          };
        },
        dial: async () => {
          throw new Error("no dial");
        },
      };
      const c = new HTTPClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        connector,
      });
      c.use(async (ctx, next) => {
        queueMicrotask(() => order.push("tick"));
        return await next(ctx);
      });
      await c.send("/", {}, messageZ, messageZ);
      expect(order).toEqual(["fetch", "tick"]);
    });

    test("starts the timeout after the connector is set up", async () => {
      const base = defaultConnector();
      // A setup that takes longer than the timeout, as a cold Node connector can.
      const setup = sleep.sleep(TimeSpan.milliseconds(100));
      const connector: Connector = {
        ...base,
        ready: async () => {
          await setup;
          await base.ready?.();
        },
        fetch: async (target, init) => {
          await setup;
          return await base.fetch(target, init);
        },
      };
      server = createServer((_, res) => {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ id: 1 }));
      });
      await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
      const { port } = server.address() as AddressInfo;
      const c = new HTTPClient({
        endpoint: new url.URL({ host: "127.0.0.1", port }),
        codec: new binary.JSONCodec(),
        timeout: TimeSpan.milliseconds(50),
        connector,
      });
      expect(await c.send("/", {}, messageZ, messageZ)).toEqual({ id: 1 });
    });

    test("rejects a send whose response body never ends", async () => {
      const c = await serve((_, res) => {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.write("{");
      });
      await expect(c.send("/stall", {}, messageZ, messageZ)).rejects.toThrow(
        "no response from",
      );
    });

    test.each([
      ["a zero", TimeSpan.ZERO],
      ["an infinite", Infinity],
      ["a 30 day", TimeSpan.days(30)],
      ["the largest", TimeSpan.MAX],
    ])("sends with no limit for %s timeout", async (_, timeout) => {
      const c = await serve((_, res) => {
        setTimeout(() => {
          res.writeHead(200, { "Content-Type": "application/json" });
          res.end(JSON.stringify({ id: 1 }));
        }, 20);
      }, timeout);
      expect(await c.send("/slow", {}, messageZ, messageZ)).toEqual({ id: 1 });
    });
  });

  describe("a response larger than the client reads", () => {
    const LIMIT = 1024;
    let server: Server;
    let c: HTTPClient;
    // Resolves when the client closes the connection of a request.
    let closed: Promise<void>;

    const serve = async (handler: RequestListener): Promise<void> => {
      closed = new Promise((resolve) => {
        server = createServer((req, res) => {
          res.once("close", resolve);
          handler(req, res);
        });
      });
      await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
      const address = server.address();
      if (address == null || typeof address === "string")
        throw new Error("server is not listening on a port");
      c = new HTTPClient({
        endpoint: new url.URL({ host: "127.0.0.1", port: address.port }),
        codec: new binary.JSONCodec(),
        responseSizeLimit: LIMIT,
      });
    };

    // sized returns a JSON message of size bytes.
    const sized = (size: number): Buffer => {
      const empty = JSON.stringify({ message: "" }).length;
      return Buffer.from(JSON.stringify({ message: "a".repeat(size - empty) }));
    };

    afterEach(async () => {
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
    });

    test("reads a body of exactly the limit", async () => {
      await serve((_, res) => res.end(sized(LIMIT)));
      const { message } = await c.send("/", {}, messageZ, messageZ);
      expect(message).toMatch(/^a+$/);
    });

    test.each([200, 400, 500])(
      "stops a body that does not end, with status %d",
      async (status) => {
        await serve((_, res) => {
          res.writeHead(status, { "Content-Type": "application/json" });
          res.write(sized(LIMIT + 1));
        });
        for (const run of [
          () => c.send("/", {}, messageZ, messageZ),
          () => c.upload("/", encodeJSON({}), { encoding: "JSON" }, messageZ),
        ]) {
          const err = await run().catch((e: unknown) => e);
          expect(err).toBeInstanceOf(ReceiveOverflow);
          expect((err as Error).message).toContain(`more than ${LIMIT} bytes`);
        }
        await closed;
      },
    );

    test("counts the bytes after decompression", async () => {
      const body = gzipSync(sized(LIMIT + 1));
      expect(body.byteLength).toBeLessThan(LIMIT);
      await serve((_, res) => {
        res.writeHead(200, { "Content-Encoding": "gzip" });
        res.end(body);
      });
      await expect(c.send("/", {}, messageZ, messageZ)).rejects.toThrow(
        ReceiveOverflow,
      );
    });

    test("does not limit a download", async () => {
      await serve((_, res) => res.end(Buffer.alloc(LIMIT * 100)));
      const body = await c.download("/", {}, messageZ, { encoding: "CSV" });
      const { byteLength } = await new Response(body).arrayBuffer();
      expect(byteLength).toBe(LIMIT * 100);
    });
  });

  describe("close before the response", () => {
    let server: Server;
    let requests: number;

    beforeEach(async () => {
      requests = 0;
      server = createServer((req) => {
        requests++;
        req.socket.destroy();
      });
      await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    });

    afterEach(async () => {
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
    });

    test("the breaker does not resend a request the server received", async () => {
      const { port } = server.address() as AddressInfo;
      const c = new HTTPClient({
        endpoint: new url.URL({ host: "127.0.0.1", port }),
        codec: new binary.JSONCodec(),
      });
      const unary = unaryWithBreaker(c, {
        maxRetries: 2,
        baseInterval: TimeSpan.milliseconds(1),
      });
      const err = await unary
        .send("/close", {}, messageZ, messageZ)
        .catch((e: unknown) => e);
      expect(Unreachable.matches(err)).toBe(true);
      expect(requests).toBe(1);
    });
  });

  describe("reset while reading the response body", () => {
    let server: Server;
    let c: HTTPClient;
    let requests: number;

    const serve = async (status: number): Promise<void> => {
      requests = 0;
      server = createServer((req, res) => {
        requests++;
        res.writeHead(status, {
          "Content-Type": "application/json",
          "Content-Length": "100",
        });
        res.write("{", () => req.socket.destroy());
      });
      await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
      const address = server.address();
      if (address == null || typeof address === "string")
        throw new Error("server is not listening on a port");
      c = new HTTPClient({
        endpoint: new url.URL({ host: "127.0.0.1", port: address.port }),
        codec: new binary.JSONCodec(),
      });
    };

    afterEach(async () => {
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
    });

    test("send throws unreachable", async () => {
      await serve(200);
      await expect(c.send("/reset", {}, messageZ, messageZ)).rejects.toThrow(
        Unreachable,
      );
    });

    test("the breaker does not resend a delivered request", async () => {
      await serve(200);
      const unary = unaryWithBreaker(c, {
        maxRetries: 2,
        baseInterval: TimeSpan.milliseconds(1),
      });
      const err = await unary
        .send("/reset", {}, messageZ, messageZ)
        .catch((e: unknown) => e);
      expect(Unreachable.matches(err)).toBe(true);
      expect(requests).toBe(1);
    });

    test("upload throws unreachable", async () => {
      await serve(200);
      await expect(
        c.upload("/reset", encodeJSON({}), { encoding: "JSON" }, messageZ),
      ).rejects.toThrow(Unreachable);
    });

    test("download throws unreachable for an error response", async () => {
      await serve(400);
      await expect(
        c.download("/reset", {}, messageZ, { encoding: "JSON" }),
      ).rejects.toThrow(Unreachable);
    });
  });

  describe("upload", () => {
    test("blob body", async () => {
      const body = new Blob([JSON.stringify({ id: 1, message: "hello" })], {
        type: "application/json",
      });
      const response = await client.upload(
        "/echo",
        body,
        { encoding: "JSON" },
        messageZ,
      );
      expect(response).toEqual({ id: 2, message: "hello" });
    });

    test("bytes body", async () => {
      const body = encodeJSON({ id: 1, message: "hello" });
      const response = await client.upload(
        "/echo",
        body,
        { encoding: "JSON" },
        messageZ,
      );
      expect(response).toEqual({ id: 2, message: "hello" });
    });

    test("readable stream body", async () => {
      const bytes = encodeJSON({ id: 1, message: "hello" });
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(bytes);
          controller.close();
        },
      });
      const response = await client.upload(
        "/echo",
        body,
        { encoding: "JSON" },
        messageZ,
      );
      expect(response).toEqual({ id: 2, message: "hello" });
    });

    test("not found", async () => {
      await expect(
        client.upload("/not-found", encodeJSON({}), { encoding: "JSON" }, messageZ),
      ).rejects.toThrow("Not Found");
    });

    test("params reach the server as a single JSON request param", async () => {
      const response = await client.upload(
        "/paramEcho",
        encodeJSON({ message: "params" }),
        {
          encoding: "JSON",
          params: { fileName: "My Log.json", project: "project:abc" },
          paramsSchema: paramsZ,
        },
        messageZ,
      );
      expect(JSON.parse(response.message ?? "")).toEqual({
        file_name: "My Log.json",
        project: "project:abc",
      });
    });

    test("the server sees no request params when params are omitted", async () => {
      const response = await client.upload(
        "/paramEcho",
        encodeJSON({ message: "params" }),
        { encoding: "JSON" },
        messageZ,
      );
      expect(response.message).toEqual("");
    });

    test("params failing their schema reject before the request is sent", async () => {
      await expect(
        client.upload(
          "/paramEcho",
          encodeJSON({ message: "params" }),
          {
            encoding: "JSON",
            params: { fileName: "My Log.json", project: 42 as unknown as string },
            paramsSchema: paramsZ,
          },
          messageZ,
        ),
      ).rejects.toThrow(zod.ParseError);
    });

    test("unreachable", async () => {
      const c = new HTTPClient({
        endpoint: new url.URL({
          host: "127.0.0.1",
          protocol: "http",
          port: 9999,
          pathPrefix: "unary",
        }),
        codec: new binary.JSONCodec(),
      });
      await expect(
        c.upload("/echo", encodeJSON({}), { encoding: "JSON" }, messageZ),
      ).rejects.toThrow(Unreachable);
    });

    describe("in a Node runtime with a document", () => {
      beforeEach(() => {
        vi.stubGlobal("document", {});
        vi.resetModules();
      });
      afterEach(() => vi.unstubAllGlobals());

      test("should buffer a readable stream body to a blob", async () => {
        const { HTTPClient: RendererClient } = await import("@/index");
        let sent: unknown = null;
        const c = new RendererClient({
          endpoint: ENDPOINT,
          codec: new binary.JSONCodec(),
          connector: {
            fetch: async (_, init) => {
              sent = init.body;
              return new Response(encodeJSON({ id: 2 }));
            },
            dial: async () => await Promise.reject(new Error("not used")),
          },
        });
        const body = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(encodeJSON({ id: 1 }));
            controller.close();
          },
        });
        await c.upload("/echo", body, { encoding: "JSON" }, messageZ);
        expect(sent).toBeInstanceOf(Blob);
      });
    });
  });

  describe("in React Native", () => {
    // The Response of React Native has no body, and turns a stream into text.
    class NativeResponse {
      private readonly text: string;
      readonly ok = true;
      readonly status = 200;
      readonly statusText = "OK";
      constructor(body: unknown) {
        this.text = String(body);
      }
      async blob(): Promise<Blob> {
        return await Promise.resolve(new Blob([this.text]));
      }
      async arrayBuffer(): Promise<ArrayBuffer> {
        return await Promise.resolve(new TextEncoder().encode(this.text).buffer);
      }
    }

    const nativeClient = async (sent: unknown[] = []): Promise<HTTPClient> => {
      const { HTTPClient: NativeClient } = await import("@/index");
      return new NativeClient({
        endpoint: ENDPOINT,
        codec: new binary.JSONCodec(),
        connector: {
          fetch: async (_, init) => {
            sent.push(init.body);
            const res = new NativeResponse(JSON.stringify({ id: 2 }));
            return await Promise.resolve(Object.assign(res, { body: null }));
          },
          dial: async () => await Promise.reject(new Error("not used")),
        },
      });
    };

    beforeEach(() => {
      vi.stubGlobal("document", {});
      vi.stubGlobal("Response", NativeResponse);
      vi.resetModules();
    });
    afterEach(() => vi.unstubAllGlobals());

    test("should send without a ReadableStream global", async () => {
      vi.stubGlobal("ReadableStream", undefined);
      const c = await nativeClient();
      await expect(c.send("/echo", {}, messageZ, messageZ)).resolves.toEqual({ id: 2 });
    });

    test("should upload the bytes of a readable stream", async () => {
      const sent: unknown[] = [];
      const c = await nativeClient(sent);
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(new Uint8Array([1, 2]));
          controller.enqueue(new Uint8Array([3]));
          controller.close();
        },
      });
      await c.upload("/echo", body, { encoding: "JSON" }, messageZ);
      expect(sent).toEqual([new Uint8Array([1, 2, 3])]);
    });

    test("should say how to download when a response has no stream", async () => {
      const c = await nativeClient();
      await expect(
        c.download("/echo", {}, messageZ, { encoding: "JSON" }),
      ).rejects.toThrow("do not set EXPO_PUBLIC_USE_RN_FETCH");
    });
  });

  describe("download", () => {
    test("returns the response body as a byte stream", async () => {
      const stream = await client.download(
        "/echo",
        { id: 1, message: "hello" },
        messageZ,
        { encoding: "JSON" },
      );
      expect(stream).toBeInstanceOf(ReadableStream);
      const decoded = await new Response(stream).json();
      expect(decoded).toEqual({ id: 2, message: "hello" });
    });

    test("sends a contentType encoding verbatim as the Accept header", async () => {
      const stream = await client.download(
        "/echo",
        { id: 1, message: "hello" },
        messageZ,
        { encoding: { contentType: "application/json" } },
      );
      const decoded = await new Response(stream).json();
      expect(decoded).toEqual({ id: 2, message: "hello" });
    });

    test("rejects a contentType the server cannot produce", async () => {
      await expect(
        client.download("/echo", {}, messageZ, {
          encoding: { contentType: "application/vnd.unknown" },
        }),
      ).rejects.toThrow("Not Acceptable");
    });

    test("params reach the server as a single JSON request param", async () => {
      const stream = await client.download(
        "/paramEcho",
        { message: "params" },
        messageZ,
        {
          encoding: "JSON",
          params: { fileName: "My Log.json", project: "project:abc" },
          paramsSchema: paramsZ,
        },
      );
      const decoded = await new Response(stream).json();
      expect(JSON.parse(decoded.message)).toEqual({
        file_name: "My Log.json",
        project: "project:abc",
      });
    });

    test("the server sees no request params when params are omitted", async () => {
      const stream = await client.download(
        "/paramEcho",
        { message: "params" },
        messageZ,
        { encoding: "JSON" },
      );
      const decoded = await new Response(stream).json();
      expect(decoded.message).toEqual("");
    });

    test("not found", async () => {
      await expect(
        client.download("/not-found", {}, messageZ, { encoding: "JSON" }),
      ).rejects.toThrow("Not Found");
    });

    const TRUNCATED = { encoding: { contentType: "application/x-truncated" } };

    test("rejects with the error of an encoder that fails before it writes", async () => {
      await expect(
        client.download("/truncated", { id: 0, message: "ab" }, messageZ, TRUNCATED),
      ).rejects.toThrow("truncating encoder failed partway");
    });

    test("rejects a body the server cuts short", async () => {
      const read = async (): Promise<ArrayBuffer> => {
        const stream = await client.download(
          "/truncated",
          { id: 1 << 14, message: "ab" },
          messageZ,
          TRUNCATED,
        );
        return await new Response(stream).arrayBuffer();
      };
      // The cut can land before fetch resolves the response or while the body is
      // read, depending on how the bytes arrive.
      await expect(read()).rejects.toSatisfy(
        (e) =>
          e instanceof Unreachable ||
          (e instanceof TypeError && e.message === "terminated"),
      );
    });

    test("unreachable", async () => {
      const c = new HTTPClient({
        endpoint: new url.URL({
          host: "127.0.0.1",
          protocol: "http",
          port: 9999,
          pathPrefix: "unary",
        }),
        codec: new binary.JSONCodec(),
      });
      await expect(
        c.download("/echo", {}, messageZ, { encoding: "JSON" }),
      ).rejects.toThrow(Unreachable);
    });
  });
});
