// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  FreighterError,
  HTTPStatusError,
  type Middleware,
  RequestTooLarge,
} from "@synnaxlabs/freighter";
import { errors, id, runtime, TimeSpan, url, uuid } from "@synnaxlabs/x";
import { beforeAll, describe, expect, onTestFinished, test, vi } from "vitest";

import {
  AccessDeniedError,
  AccountLinkedError,
  AccountUnlinkedError,
  APIKeyUnavailableError,
  AuthError,
  ContiguityError,
  ControlError,
  CrossedLinkError,
  DisconnectedError,
  DiskFullError,
  ExpiredLicenseError,
  GlobalLinkError,
  InProgressError,
  InternalError,
  InvalidCredentialsError,
  InvalidLicenseError,
  InvalidTokenError,
  isConnectionError,
  KeyExchangeRefused,
  LicenseError,
  LicenseFingerprintError,
  LicenseLimitError,
  MissingLicenseError,
  MultipleFoundError,
  NotCachedError,
  NotFoundError,
  NoTLS,
  PasswordChangedError,
  PasswordExistsError,
  PathError,
  ProviderLinkedError,
  ProviderRefusedError,
  PullFirstError,
  QueryError,
  RepeatedUsernameError,
  RequiresTLS,
  ReversalTooLargeError,
  RouteError,
  SessionRevokedError,
  Timeout,
  UnauthorizedError,
  UnexpectedError,
  Unreachable,
  UnsupportedRuntimeError,
  UntrustedCertificate,
  UploadRejectedError,
  ValidationError,
} from "@/index";
import { status } from "@/status";
import { createTestClient } from "@/testutil";
import { Transport } from "@/transport";

// A transport registers the decoders of every error the Core sends.
beforeAll(
  () =>
    new Transport({ url: new url.URL({ host: "localhost", port: 1 }), insecure: true }),
);

// The client raises these, and Freighter's base type is never sent alone.
const NOT_SENT = new Set([
  ContiguityError.TYPE,
  DisconnectedError.TYPE,
  FreighterError.TYPE,
  HTTPStatusError.TYPE,
  RequestTooLarge.TYPE,
  ReversalTooLargeError.TYPE,
  UnsupportedRuntimeError.TYPE,
  UploadRejectedError.TYPE,
]);

// The Core sends sy.internal for a panic. InternalError holds the client's own failure
// kinds, so the client decodes the Core's payload as an UnexpectedError.
const DECODED_AS = new Map([[InternalError.TYPE, UnexpectedError]]);

const isTypedClass = (value: unknown): value is errors.TypedClass =>
  typeof value === "function" &&
  "TYPE" in value &&
  typeof value.TYPE === "string" &&
  "matchExact" in value;

const payloadData = (type: string): string =>
  type === PathError.TYPE
    ? JSON.stringify({
        path: ["a"],
        error: errors.encode(new ValidationError("message")),
      })
    : "message";

describe("decode", () => {
  test.each([
    ["sy.querying", UnexpectedError],
    ["sy.validation_failed", UnexpectedError],
    ["sy.auth.access_denied_other", AuthError],
  ])("does not decode %s as a refusal", (type, expected) => {
    expect(errors.decode({ type, data: "unknown" })).toBeInstanceOf(expected);
  });

  test("decodes every error type the Core sends to its own class", async () => {
    const classes = [
      ...Object.values(await import("@/index")),
      ...Object.values(await import("@synnaxlabs/freighter")),
    ].filter(isTypedClass);
    const types = classes.map((c) => c.TYPE);
    expect(types).toContain(NotFoundError.TYPE);
    expect(types).toContain(Unreachable.TYPE);
    for (const errorClass of classes) {
      if (NOT_SENT.has(errorClass.TYPE)) continue;
      const decoded = errors.decode({
        type: errorClass.TYPE,
        data: payloadData(errorClass.TYPE),
      });
      const expected = DECODED_AS.get(errorClass.TYPE);
      if (expected != null) {
        expect(decoded, errorClass.TYPE).toBeInstanceOf(expected);
        expect(expected.matchExact(decoded), errorClass.TYPE).toBe(true);
        continue;
      }
      expect(decoded, errorClass.TYPE).toBeInstanceOf(errorClass);
      expect(errorClass.matchExact(decoded), errorClass.TYPE).toBe(true);
    }
  });
});

describe("error", () => {
  describe("type matching", () => {
    const ERRORS: [string, Error, errors.Matchable][] = [
      [ValidationError.TYPE, new ValidationError(), ValidationError],
      [
        PathError.TYPE,
        new PathError("field", new ValidationError("message")),
        PathError,
      ],
      [AuthError.TYPE, new AuthError(), AuthError],
      [InvalidTokenError.TYPE, new InvalidTokenError(), InvalidTokenError],
      [SessionRevokedError.TYPE, new SessionRevokedError(), SessionRevokedError],
      [PasswordChangedError.TYPE, new PasswordChangedError(), PasswordChangedError],
      [UnexpectedError.TYPE, new UnexpectedError("message"), UnexpectedError],
      [QueryError.TYPE, new QueryError("message"), QueryError],
      [NotFoundError.TYPE, new NotFoundError("message"), NotFoundError],
      [MultipleFoundError.TYPE, new MultipleFoundError("message"), MultipleFoundError],
      [NotCachedError.TYPE, new NotCachedError("message"), NotCachedError],
      [RouteError.TYPE, new RouteError("message", ""), RouteError],
      [ControlError.TYPE, new ControlError("message"), ControlError],
      [UnauthorizedError.TYPE, new UnauthorizedError("message"), UnauthorizedError],
      [ContiguityError.TYPE, new ContiguityError("message"), ContiguityError],
      [LicenseError.TYPE, new LicenseError("message"), LicenseError],
      [
        MissingLicenseError.TYPE,
        new MissingLicenseError("message"),
        MissingLicenseError,
      ],
      [
        ExpiredLicenseError.TYPE,
        new ExpiredLicenseError("message"),
        ExpiredLicenseError,
      ],
      [
        InvalidLicenseError.TYPE,
        new InvalidLicenseError("message"),
        InvalidLicenseError,
      ],
      [
        LicenseFingerprintError.TYPE,
        new LicenseFingerprintError("message"),
        LicenseFingerprintError,
      ],
      [LicenseLimitError.TYPE, new LicenseLimitError("message"), LicenseLimitError],
    ];
    ERRORS.forEach(([typeName, error, type]) =>
      test(`matches ${typeName}`, () => {
        expect(type.matches(error)).toBe(true);
      }),
    );
  });

  describe("encode", () => {
    test("encodes synnax errors into a payload", () => {
      const payload = errors.encode(new NotFoundError("nope"));
      expect(payload.type).toBe(NotFoundError.TYPE);
      expect(payload.data).toBe("nope");
    });

    test("round trips a refused Sift upload with its heading and reason", () => {
      const err = new UploadRejectedError("Failed to upload to Sift", "no channels");
      expect(err.message).toBe("Failed to upload to Sift: no channels");
      const decoded = errors.decode(errors.encode(err));
      expect(decoded).toBeInstanceOf(UploadRejectedError);
      expect(decoded?.message).toBe(err.message);
      expect((decoded as UploadRejectedError).toStatus()).toEqual({
        message: "Failed to upload to Sift",
        description: "no channels",
      });
    });

    test("round trips a synnax error through the registry", () => {
      const decoded = errors.decode(errors.encode(new NotFoundError("nope")));
      expect(NotFoundError.matches(decoded)).toBe(true);
    });

    test("decodes a keyed create that is still in progress", () => {
      const decoded = errors.decode({
        type: "sy.idempotency.in_progress",
        data: "a request with this idempotency key is in progress",
      });
      expect(decoded?.constructor).toBe(InProgressError);
      expect(decoded?.message).toEqual(
        "a request with this idempotency key is in progress",
      );
    });

    test("decodes a write that the Core refused for its full disk", () => {
      const decoded = errors.decode({
        type: "sy.storage.full",
        data: "the disk is full: no space left on device",
      });
      expect(decoded?.constructor).toBe(DiskFullError);
      expect(decoded?.message).toEqual("the disk is full: no space left on device");
    });

    test("decodes a unique violation of the Core as a plain query error", () => {
      const decoded = errors.decode({
        type: "sy.query.unique_violation",
        data: "0.name: channel with name 'pt' already exists",
      });
      expect(decoded?.constructor).toBe(QueryError);
      expect(decoded?.message).toEqual("0.name: channel with name 'pt' already exists");
    });

    test("decodes a writer that the Core refused for its control subject as a plain control error", () => {
      const decoded = errors.decode({
        type: "sy.control.subject_taken",
        data: "control subject [a]<a> is already registered in the region",
      });
      expect(decoded?.constructor).toBe(ControlError);
      expect(decoded?.message).toEqual(
        "control subject [a]<a> is already registered in the region",
      );
    });

    test("round trips an API key that cannot load through the registry", () => {
      const decoded = errors.decode(errors.encode(new APIKeyUnavailableError("gone")));
      expect(APIKeyUnavailableError.matches(decoded)).toBe(true);
      expect(decoded?.message).toEqual("gone");
    });

    test("round trips a repeated username as an auth error", () => {
      const decoded = errors.decode(errors.encode(new RepeatedUsernameError("taken")));
      expect(RepeatedUsernameError.matches(decoded)).toBe(true);
      expect(AuthError.matches(decoded)).toBe(true);
    });

    test("round trips an existing password as an auth error", () => {
      const decoded = errors.decode(errors.encode(new PasswordExistsError("set")));
      expect(PasswordExistsError.matches(decoded)).toBe(true);
      expect(AuthError.matches(decoded)).toBe(true);
    });

    test.each([
      ["refused provider login", ProviderRefusedError],
      ["unlinked account", AccountUnlinkedError],
    ])("round trips a %s as an auth error", (_, Err) => {
      const decoded = errors.decode(errors.encode(new Err("refused")));
      expect(Err.matches(decoded)).toBe(true);
      expect(AuthError.matches(decoded)).toBe(true);
      expect(InvalidCredentialsError.matches(decoded)).toBe(false);
    });

    test.each([
      ["provider linked", ProviderLinkedError],
      ["account linked", AccountLinkedError],
      ["pull first", PullFirstError],
      ["crossed link", CrossedLinkError],
      ["global link", GlobalLinkError],
    ])("round trips a %s error as a validation error", (_, Err) => {
      const decoded = errors.decode(errors.encode(new Err("linked")));
      expect(Err.matches(decoded)).toBe(true);
      expect(ValidationError.matches(decoded)).toBe(true);
    });

    test("round trips a path error through the registry", () => {
      const original = new PathError("field", new ValidationError("bad"));
      const decoded = errors.decode(errors.encode(original));
      expect(PathError.matches(decoded)).toBe(true);
      expect((decoded as PathError).path).toEqual(["field"]);
    });

    test("encodes a path error with nothing around it as its path and error", () => {
      const { data } = errors.encode(
        new PathError("field", new ValidationError("bad")),
      );
      expect(Object.keys(JSON.parse(data))).toEqual(["path", "error"]);
    });

    test("round trips the text before a path error and the errors beside it", () => {
      const original = new PathError(
        ["channels", "0"],
        new ValidationError("no channel"),
        {
          prefix: "logs/events.json",
          others: [
            new ValidationError("plain"),
            new PathError("name", new ValidationError("taken"), {
              prefix: "logs/faults.json",
            }),
          ],
        },
      );
      const decoded = errors.decode(errors.encode(original));
      if (!PathError.matchExact(decoded)) throw new Error("the error has no path");
      expect(decoded.message).toBe(
        "logs/events.json: channels.0: no channel\nplain\n" +
          "logs/faults.json: name: taken",
      );
      expect(decoded.path).toEqual(["channels", "0"]);
      expect(decoded.error.message).toBe("no channel");
      const [plain, nested] = decoded.others;
      expect(ValidationError.matches(plain)).toBe(true);
      if (!PathError.matchExact(nested)) throw new Error("the error has no path");
      expect(nested.prefix).toBe("logs/faults.json");
      expect(nested.path).toEqual(["name"]);
    });

    test("decodes the others of the Core in the order of its join", () => {
      const decoded = errors.decode({
        type: PathError.TYPE,
        data: JSON.stringify({
          error: { type: ValidationError.TYPE, data: "required" },
          path: ["name"],
          others: [
            { type: ValidationError.TYPE, data: "first" },
            { type: ValidationError.TYPE, data: "third" },
          ],
        }),
      });
      expect(decoded).toHaveProperty("message", "name: required\nfirst\nthird");
    });

    test("returns null for foreign typed errors so the registry falls through", () => {
      class ForeignError extends errors.createTyped("foreign") {}
      const payload = errors.encode(new ForeignError("boom"));
      expect(payload.type).toBe(errors.UNKNOWN);
      expect(payload.data).toBe("boom");
    });
  });
});

describe("unreachable Core", () => {
  const endpoint = new url.URL({ host: "core.example.com", port: 9090 });

  const failWith = async (err: Error): Promise<unknown> => {
    const unreachable: Middleware = async (ctx, next) => {
      if (ctx.target.endsWith("/channel/retrieve")) throw err;
      return await next(ctx);
    };
    const client = createTestClient({
      cache: false,
      middleware: [unreachable],
      retry: { baseInterval: TimeSpan.milliseconds(5), scale: 1, maxRetries: 0 },
    });
    try {
      return await client.channels
        .retrieve(["no-such-channel"])
        .catch((e: unknown) => e);
    } finally {
      await client.close();
    }
  };

  test("should name the Core in an Unreachable error", async () => {
    const err = await failWith(new Unreachable({ url: endpoint }));
    expect(err).toHaveProperty("message", "Cannot reach Core at core.example.com:9090");
  });

  test("should put an IPv6 host in brackets", async () => {
    const err = await failWith(
      new Unreachable({ url: endpoint.replace({ host: "::1" }) }),
    );
    expect(err).toHaveProperty("message", "Cannot reach Core at [::1]:9090");
  });

  test("should keep the hint of an Unreachable error", async () => {
    const err = await failWith(new Unreachable({ url: endpoint, hint: "Check TLS" }));
    expect(err).toHaveProperty(
      "message",
      "Cannot reach Core at core.example.com:9090. Check TLS",
    );
  });
});

describe("TLS mismatch", () => {
  const failWith = async (err: Error): Promise<unknown> => {
    const mismatch: Middleware = async (ctx, next) => {
      if (ctx.target.endsWith("/channel/retrieve")) throw err;
      return await next(ctx);
    };
    const client = createTestClient({
      cache: false,
      middleware: [mismatch],
      retry: { baseInterval: TimeSpan.milliseconds(5), scale: 1, maxRetries: 0 },
    });
    try {
      return await client.channels
        .retrieve(["no-such-channel"])
        .catch((e: unknown) => e);
    } finally {
      await client.close();
    }
  };
  const node = runtime.usesNodeNetwork();

  test("should name a Core with TLS", async () => {
    const cause = new RequiresTLS("http://core.example.com:9090/ uses TLS");
    const err = await failWith(cause);
    expect(RequiresTLS.matches(err)).toBe(true);
    expect(err).toHaveProperty(
      "message",
      expect.stringMatching(
        node
          ? / uses TLS\. Set insecure: false or SYNNAX_CLIENT_INSECURE=false\.$/
          : / uses TLS\. Connect with TLS\.$/,
      ),
    );
    expect(err).toHaveProperty("cause", cause);
  });

  test.runIf(runtime.RUNTIME === "node")(
    "should give the browser text in a page that also reports Node",
    async () => {
      vi.stubGlobal("document", {});
      onTestFinished(() => {
        vi.unstubAllGlobals();
      });
      const err = await failWith(new RequiresTLS("uses TLS"));
      expect(err).toHaveProperty(
        "message",
        expect.stringMatching(/ Connect with TLS\.$/),
      );
    },
  );

  test("should name a Core with TLS and a certificate that is not trusted", async () => {
    const untrusted = new UntrustedCertificate("not trusted");
    const err = await failWith(new RequiresTLS("uses TLS", { cause: untrusted }));
    expect(RequiresTLS.matches(err)).toBe(true);
    expect(err).toHaveProperty(
      "message",
      expect.stringContaining(
        node
          ? " uses TLS. Set insecure: false or SYNNAX_CLIENT_INSECURE=false. Set " +
              "caCert or SYNNAX_CLIENT_CA_CERT to the CA certificate that signed it."
          : " uses TLS, but this computer does not trust its certificate. Install " +
              "the Core's CA certificate, then connect with TLS. See " +
              "https://docs.synnaxlabs.com/reference/enterprise/certificates" +
              "#install-the-certificate.",
      ),
    );
  });

  test("should name a certificate that is not trusted", async () => {
    const err = await failWith(new UntrustedCertificate("not trusted"));
    expect(UntrustedCertificate.matches(err)).toBe(true);
    expect(err).toHaveProperty(
      "message",
      expect.stringMatching(
        node
          ? /^The certificate of the Core at .+ is not trusted\. Set caCert/
          : /^This computer does not trust the certificate of the Core at .+\. Install the Core's CA certificate\. See https:/,
      ),
    );
  });

  test.each([
    ["expired", /^The certificate of the Core at .+ has expired\. Renew it/],
    ["not_yet_valid", /^The certificate of the Core at .+ is not valid yet\. Correct/],
    ["hostname", /^The certificate of the Core at .+ is not valid for .+\. Connect to/],
  ] as const)("should name a certificate problem: %s", async (problem, message) => {
    const cause = new UntrustedCertificate("bad certificate", { problem });
    const err = await failWith(cause);
    expect(UntrustedCertificate.matches(err)).toBe(true);
    expect(err).toHaveProperty("message", expect.stringMatching(message));
    expect(err).toHaveProperty("message", expect.not.stringContaining("caCert"));
    expect(err).toMatchObject({ problem, cause });
  });

  test.runIf(node)(
    "should name an expired certificate of a Core with TLS for a client without it",
    async () => {
      const cause = new UntrustedCertificate("expired", { problem: "expired" });
      const err = await failWith(new RequiresTLS("uses TLS", { cause }));
      expect(RequiresTLS.matches(err)).toBe(true);
      expect(err).toHaveProperty(
        "message",
        expect.stringMatching(
          /SYNNAX_CLIENT_INSECURE=false\. Its certificate has expired\. Renew it/,
        ),
      );
    },
  );

  test("should name a Core without TLS", async () => {
    const err = await failWith(new NoTLS("no TLS"));
    expect(NoTLS.matches(err)).toBe(true);
    expect(err).toHaveProperty(
      "message",
      expect.stringMatching(
        node
          ? / does not use TLS\. If it runs with --insecure, set insecure: true or /
          : / does not use TLS\. Connect without TLS\.$/,
      ),
    );
  });
});

describe("isConnectionError", () => {
  test("matches a send that timed out", () => {
    expect(isConnectionError(new Timeout("no response"))).toBe(true);
  });

  test.each([
    new NoTLS("no TLS"),
    new RequiresTLS("uses TLS"),
    new UntrustedCertificate("not trusted"),
    new KeyExchangeRefused("refused"),
  ])("matches a TLS mismatch: %s", (err) => {
    expect(isConnectionError(err)).toBe(true);
  });
});

describe("AccessDeniedError", () => {
  test("should lead the description with a plain denial", () => {
    const err = new AccessDeniedError("access denied: auth error");
    const stat = status.fromException(err, "Failed to delete range");
    expect(stat.variant).toBe("error");
    expect(stat.message).toBe("Failed to delete range");
    expect(stat.description).toBe(
      "You do not have permission to do that. Access denied: auth error",
    );
  });

  test("should survive the wire as a denial that still renders", () => {
    const decoded = errors.decode(errors.encode(new AccessDeniedError("nope")));
    expect(AccessDeniedError.matches(decoded)).toBe(true);
    expect(status.fromException(decoded, "Failed to delete range").description).toBe(
      "You do not have permission to do that. Nope",
    );
  });
});

const client = createTestClient();

test("client", async () => {
  expect.assertions(2);
  try {
    await client.channels.retrieve(id.create());
  } catch (e) {
    expect(NotFoundError.matches(e)).toBe(true);
  }
  try {
    await client.schematics.retrieve(uuid.create());
  } catch (e) {
    expect(NotFoundError.matches(e)).toBe(true);
  }
});
