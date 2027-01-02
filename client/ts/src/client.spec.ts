// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { execFileSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createServer as createHTTPServer } from "node:http";
import { createServer, type Server } from "node:https";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { type Middleware, RequestTooLarge, trustCA } from "@synnaxlabs/freighter";
import { id, TimeSpan, url } from "@synnaxlabs/x";
import {
  afterAll,
  afterEach,
  assert,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";
import { WebSocketServer } from "ws";
import * as z from "zod";

import { auth } from "@/auth";
import { connection } from "@/connection";
import { impact } from "@/impact";
import {
  APIKeyUnavailableError,
  DisconnectedError,
  InvalidCredentialsError,
  NoTLS,
  Synnax,
  TooLargeError,
  Unreachable,
  UnsupportedRuntimeError,
  UntrustedCertificate,
  ValidationError,
} from "@/index";
import { label } from "@/label";
import { project } from "@/project";
import { table } from "@/table";
import {
  createTestClient,
  createTestClientWithPolicy,
  TEST_CREDENTIALS,
  testCoreAddress,
} from "@/testutil";
import { Transport } from "@/transport";

const reasonOf = (status: connection.Status): connection.Reason | undefined =>
  status.variant === "error" ? status.details.reason : undefined;

const spyOnCloseOf = (client: Synnax, field: "conn" | "cache") =>
  vi.spyOn(client[field], "close");

const FAST_RETRY = {
  baseInterval: TimeSpan.milliseconds(5),
  scale: 1,
  maxRetries: 2,
};

describe("constructor", () => {
  beforeEach(() => {
    vi.stubEnv("SYNNAX_CLIENT_HOST", "core.env");
    vi.stubEnv("SYNNAX_CLIENT_PORT", "9091");
    vi.stubEnv("SYNNAX_CLIENT_API_KEY", "syk_env");
    vi.stubEnv("SYNNAX_CLIENT_INSECURE", "true");
  });

  afterEach(() => {
    vi.unstubAllEnvs();
  });

  it("should fill the missing options from the variables", async () => {
    const client = new Synnax();
    expect(client.params).toMatchObject({
      host: "core.env",
      port: 9091,
      insecure: true,
    });
    await client.close();
  });

  it("should use an argument over its variable", async () => {
    const client = new Synnax({ host: "rig", port: 1 });
    expect(client.params).toMatchObject({
      host: "rig",
      port: 1,
      insecure: true,
    });
    await client.close();
  });

  it("should throw when no argument, variable, or Synnax Desktop gives a host", () => {
    vi.stubEnv("SYNNAX_CLIENT_HOST", "");
    vi.stubEnv("SYNNAX_HOST", "");
    const home = mkdtempSync(join(tmpdir(), "synnax-home-"));
    vi.stubEnv("HOME", home);
    vi.stubEnv("USERPROFILE", home);
    vi.stubEnv("LOCALAPPDATA", join(home, "AppData", "Local"));
    vi.stubEnv("XDG_CONFIG_HOME", join(home, ".config"));
    try {
      expect(() => new Synnax()).toThrow(ValidationError);
      expect(() => new Synnax()).toThrow(/^give a host, or set SYNNAX_CLIENT_HOST$/);
    } finally {
      rmSync(home, { recursive: true });
    }
  });
});

describe("constructor in an edge runtime", () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each<[string, () => void, string]>([
    [
      "Cloudflare Workers",
      () => vi.stubGlobal("navigator", { userAgent: "Cloudflare-Workers" }),
      "Cloudflare Workers cannot run the Synnax client",
    ],
    [
      "the Vercel Edge runtime",
      () => vi.stubGlobal("EdgeRuntime", "edge-runtime"),
      "The Vercel Edge runtime cannot run the Synnax client",
    ],
  ])("should throw in %s", (_, stub, message) => {
    stub();
    const construct = () => new Synnax({ host: "localhost", port: 9090 });
    expect(construct).toThrow(UnsupportedRuntimeError);
    expect(construct).toThrow(message);
    expect(construct).toThrow(
      "https://docs.synnaxlabs.com/reference/client#typescript-client-support",
    );
  });
});

describe("constructor without crypto", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("should name the polyfill that React Native needs", () => {
    vi.stubGlobal("crypto", undefined);
    const construct = () => new Synnax({ host: "localhost", port: 9090 });
    expect(construct).toThrow(UnsupportedRuntimeError);
    expect(construct).toThrow("install react-native-get-random-values");
  });
});

describe.skipIf(process.platform === "win32")("constructor with Synnax Desktop", () => {
  let home: string;

  beforeEach(() => {
    home = mkdtempSync(join(tmpdir(), "synnax-home-"));
    vi.stubEnv("SYNNAX_CLIENT_HOST", "");
    vi.stubEnv("SYNNAX_HOST", "");
    vi.stubEnv("SYNNAX_CLIENT_API_KEY", "");
    vi.stubEnv("SYNNAX_API_KEY", "");
    vi.stubEnv("HOME", home);
    vi.stubEnv("XDG_CONFIG_HOME", join(home, ".config"));
    mkdirSync(join(home, ".synnax"));
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    rmSync(home, { recursive: true });
  });

  // Saves a desktop.json for the Core at the address, with a helper that runs script.
  const writeDesktop = (
    script: string | null,
    { host, port }: { host: string; port: number } = { host: "127.0.0.1", port: 1 },
  ): void => {
    const helper = join(home, "synnax-desktop-key");
    if (script != null) {
      writeFileSync(helper, `#!/bin/sh\n${script}\n`);
      chmodSync(helper, 0o755);
    }
    writeFileSync(
      join(home, ".synnax", "desktop.json"),
      JSON.stringify({ host, port, insecure: true, api_key_helper: helper }),
    );
  };

  const createClient = (): Synnax =>
    new Synnax({ retry: FAST_RETRY, onRetry: () => {}, onInternalError: () => {} });

  it("should run the key helper without blocking other tasks", async () => {
    const started = join(home, "started");
    writeDesktop(`touch ${started}\nsleep 1\necho syk_slow`);
    const start = performance.now();
    const client = createClient();
    expect(performance.now() - start).toBeLessThan(500);
    let ticks = 0;
    const timer = setInterval(() => (ticks += 1), 10);
    const request = client.channels.retrieve("ch").catch(() => {});
    await expect.poll(() => existsSync(started)).toBe(true);
    const before = ticks;
    await new Promise((resolve) => setTimeout(resolve, 200));
    clearInterval(timer);
    expect(ticks).toBeGreaterThan(before);
    await request;
    await client.close();
  });

  it("should reject the first request with the error of the helper", async () => {
    writeDesktop("echo 'no keychain' >&2\nexit 1", testCoreAddress());
    const client = createClient();
    await expect(client.channels.retrieve("ch")).rejects.toThrow(
      new APIKeyUnavailableError("no keychain"),
    );
    await expect.poll(() => reasonOf(client.connection.status)).toEqual("auth");
    await client.close();
  });

  it("should connect once the helper gives a key after it failed", async () => {
    const owner = createTestClient();
    const { token, key } = await owner.auth.apiKeys.create({ name: "desktop" });
    const ready = join(home, "ready");
    writeDesktop(`[ -f ${ready} ] || exit 1\necho ${token}`, testCoreAddress());
    const client = createClient();
    await expect(client.connect()).rejects.toThrow(APIKeyUnavailableError);
    writeFileSync(ready, "");
    await expect(client.connect()).resolves.toBeDefined();
    await client.close();
    await owner.auth.apiKeys.delete(key.key);
  });

  it("should tell the user to open Synnax Desktop when its helper is gone", async () => {
    writeDesktop(null);
    const client = createClient();
    await expect(client.channels.retrieve("ch")).rejects.toThrow(
      "Synnax Desktop is not running. Open it and try again.",
    );
    await client.close();
  });

  it("should stop the helper when the client closes", async () => {
    const started = join(home, "started");
    writeDesktop(`touch ${started}\nsleep 10\necho syk_slow`);
    const client = createClient();
    const request = client.channels.retrieve("ch").catch(() => {});
    await expect.poll(() => existsSync(started)).toBe(true);
    const start = performance.now();
    await client.close();
    await request;
    expect(performance.now() - start).toBeLessThan(1000);
    expect(client.auth.session).toBeUndefined();
  });
});

const CODE = {
  provider: "idp",
  code: "code",
  verifier: "verifier",
  redirectUri: "http://127.0.0.1:4242/callback",
};

// Writes a test CA and a certificate for 127.0.0.1 that the CA signs.
const createCertificates = (dir: string): void => {
  const openssl = (args: string): void => {
    execFileSync("openssl", args.split(" "), { cwd: dir, stdio: "ignore" });
  };
  const key = "-newkey rsa:2048 -nodes -days 1";
  openssl(`req -x509 ${key} -keyout ca.key -out ca.crt -subj /CN=ca`);
  openssl(`req ${key} -keyout server.key -out server.csr -subj /CN=127.0.0.1`);
  writeFileSync(join(dir, "ext.cnf"), "subjectAltName=IP:127.0.0.1\n");
  openssl(
    "x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial " +
      "-out server.crt -days 1 -extfile ext.cnf",
  );
};

const PEM = "-----BEGIN CERTIFICATE-----\n-----END CERTIFICATE-----\n";

describe("constructor with caCert", () => {
  beforeEach(() => {
    vi.stubEnv("SYNNAX_CLIENT_INSECURE", "");
    vi.stubEnv("SYNNAX_SECURE", "");
    vi.stubEnv("SYNNAX_CLIENT_CA_CERT", "");
    vi.stubEnv("SYNNAX_CA_CERT", "");
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  it("should reject a CA certificate with insecure true", () => {
    expect(
      () => new Synnax({ host: "localhost", port: 9090, insecure: true, caCert: PEM }),
    ).toThrow("caCert requires TLS; leave insecure out or set it to false");
  });

  it("should reject a CA certificate with insecure true beside SYNNAX_CA_CERT", () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.stubEnv("SYNNAX_CA_CERT", "ca.crt");
    expect(
      () => new Synnax({ host: "localhost", port: 9090, insecure: true, caCert: PEM }),
    ).toThrow("caCert requires TLS; leave insecure out or set it to false");
    vi.restoreAllMocks();
  });

  it("should use TLS when nothing gives insecure", async () => {
    const client = new Synnax({ host: "localhost", port: 9090 });
    expect(client.params.insecure).toBe(false);
    await client.close();
  });

  it("should not use TLS with insecure true", async () => {
    const client = new Synnax({ host: "localhost", port: 9090, insecure: true });
    expect(client.params.insecure).toBe(true);
    await client.close();
  });

  it("should name a Core that does not use TLS when insecure is left out", async () => {
    const server = createHTTPServer((_, res) => res.end());
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const address = server.address();
    if (address == null || typeof address === "string") throw new Error("no port");
    const { port } = address;
    const client = new Synnax({
      host: "127.0.0.1",
      port,
      ...TEST_CREDENTIALS,
      retry: FAST_RETRY,
      onRetry: () => {},
      onInternalError: () => {},
    });
    const err = await client.channels.retrieve(["ch"]).catch((e: unknown) => e);
    expect(NoTLS.matches(err)).toBe(true);
    expect(err).toHaveProperty(
      "message",
      `The Core at 127.0.0.1:${port} does not use TLS. If it runs with --insecure, ` +
        "set insecure: true or SYNNAX_CLIENT_INSECURE=true.",
    );
    expect(err).toHaveProperty(
      "cause.message",
      `https://127.0.0.1:${port}/api/v1/auth/session/create does not use TLS`,
    );
    await client.close();
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  });

  it("should name an insecure Core when insecure is left out", async () => {
    const { host, port } = testCoreAddress();
    const client = new Synnax({
      host,
      port,
      ...TEST_CREDENTIALS,
      retry: FAST_RETRY,
      onRetry: () => {},
      onInternalError: () => {},
    });
    await expect(client.channels.retrieve(["ch"])).rejects.toThrow(
      `The Core at ${host}:${port} does not use TLS. If it runs with --insecure, ` +
        "set insecure: true or SYNNAX_CLIENT_INSECURE=true.",
    );
    await client.close();
  });

  it("should reject an OpenID Connect code given with an API key", () => {
    expect(
      () => new Synnax({ host: "localhost", port: 9090, apiKey: "syk", oidc: CODE }),
    ).toThrow(
      "Give one of a username and password, an API key, or an OpenID Connect code",
    );
  });

  it("should not fill SYNNAX_CLIENT_API_KEY in next to an OpenID Connect code", async () => {
    vi.stubEnv("SYNNAX_CLIENT_API_KEY", "syk_env");
    const logins: string[] = [];
    const server = createHTTPServer((req, res) => {
      let body = "";
      req.on("data", (chunk: Buffer) => (body += chunk.toString()));
      req.on("end", () => {
        if (req.url === "/api/v1/auth/session/create") logins.push(body);
        res.statusCode = 500;
        res.end();
      });
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const address = server.address();
    if (address == null || typeof address === "string") throw new Error("no port");
    const client = new Synnax({
      host: "127.0.0.1",
      port: address.port,
      insecure: true,
      oidc: CODE,
      retry: FAST_RETRY,
      onRetry: () => {},
      onInternalError: () => {},
    });
    await client.channels.retrieve(["ch"]).catch(() => {});
    await client.close();
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
    expect(logins.length).toBeGreaterThan(0);
    logins.forEach((login) => {
      expect(login).toContain('"oidc"');
      expect(login).not.toContain("syk_env");
    });
  });

  it("should use TLS for a CA certificate with SYNNAX_CLIENT_INSECURE true", async () => {
    vi.stubEnv("SYNNAX_CLIENT_INSECURE", "true");
    const client = new Synnax({ host: "localhost", port: 9090, caCert: PEM });
    expect(client.params.insecure).toBe(false);
    await client.close();
  });

  it("should reject a CA certificate that is not PEM text", () => {
    expect(
      () =>
        new Synnax({
          host: "localhost",
          port: 9090,
          insecure: false,
          caCert: "ca.crt",
        }),
    ).toThrow("The CA certificate must be PEM text");
  });

  it("should throw a ValidationError for a CA certificate in a browser", () => {
    vi.stubGlobal("process", undefined);
    expect(
      () => new Synnax({ host: "localhost", port: 9090, insecure: false, caCert: PEM }),
    ).toThrow(ValidationError);
  });

  // An Electron renderer with nodeIntegration has both a DOM and Node.js APIs.
  describe("in a page with Node.js APIs", () => {
    beforeEach(() => vi.stubGlobal("document", {}));

    it("should throw a ValidationError for a CA certificate", () => {
      expect(
        () =>
          new Synnax({ host: "localhost", port: 9090, insecure: false, caCert: PEM }),
      ).toThrow(
        new ValidationError(
          "A page, such as a browser or an Electron renderer, cannot use caCert. Add " +
            "the CA certificate to the operating system certificate store, or " +
            "connect from the Electron main process.",
        ),
      );
    });

    it("should not read SYNNAX_CLIENT_CA_CERT", async () => {
      vi.stubEnv("SYNNAX_CLIENT_CA_CERT", join(tmpdir(), "synnax-missing-ca.pem"));
      const client = new Synnax({ host: "localhost", port: 9090 });
      expect(client.params.insecure).toBe(false);
      expect(client.params.caCert).toBeUndefined();
      await client.close();
    });

    it("should not read SYNNAX_CLIENT_HOST, or tell the user to set it", () => {
      vi.stubEnv("SYNNAX_CLIENT_HOST", "rig");
      expect(() => new Synnax({ port: 9090 })).toThrow(/^give a host$/);
    });
  });

  it("should read the SYNNAX_CLIENT_CA_CERT file in Deno", async () => {
    const dir = mkdtempSync(join(tmpdir(), "synnax-ca-"));
    onTestFinished(() => rmSync(dir, { recursive: true }));
    const path = join(dir, "ca.pem");
    writeFileSync(path, PEM);
    vi.stubEnv("SYNNAX_CLIENT_CA_CERT", path);
    const createHttpClient = vi.fn(() => ({}));
    vi.stubGlobal("Deno", { createHttpClient });
    const client = new Synnax({ host: "localhost", port: 9090 });
    expect(client.params.insecure).toBe(false);
    expect(client.params.caCert).toBe(PEM);
    expect(createHttpClient).toHaveBeenCalledWith({ caCerts: [PEM] });
    await client.close();
  });
});

describe("caCert", () => {
  beforeEach(() => {
    vi.stubEnv("SYNNAX_CLIENT_INSECURE", "");
    vi.stubEnv("SYNNAX_SECURE", "");
    vi.stubEnv("SYNNAX_CLIENT_CA_CERT", "");
    vi.stubEnv("SYNNAX_CA_CERT", "");
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  let dir: string;
  let caCert: string;
  let server: Server;
  let wss: WebSocketServer;
  let port: number;
  const requests: string[] = [];

  beforeAll(async () => {
    dir = mkdtempSync(join(tmpdir(), "client-ca-"));
    createCertificates(dir);
    caCert = readFileSync(join(dir, "ca.crt"), "utf8");
    server = createServer(
      {
        key: readFileSync(join(dir, "server.key")),
        cert: readFileSync(join(dir, "server.crt")),
      },
      (req, res) => {
        requests.push(req.url ?? "");
        res.statusCode = 500;
        res.end();
      },
    );
    wss = new WebSocketServer({ server });
    wss.on("connection", (ws) =>
      ws.send(Buffer.from(JSON.stringify({ type: "open" }))),
    );
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    ({ port } = server.address() as AddressInfo);
  });

  afterAll(async () => {
    wss.clients.forEach((ws) => ws.terminate());
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
    rmSync(dir, { recursive: true });
  });

  it.each([
    ["no insecure", {}],
    ["insecure false", { insecure: false }],
  ])("should connect with TLS and the CA certificate with %s", async (_, tls) => {
    requests.length = 0;
    const client = new Synnax({
      host: "127.0.0.1",
      port,
      ...tls,
      caCert,
      ...TEST_CREDENTIALS,
      retry: FAST_RETRY,
      onRetry: () => {},
      onInternalError: () => {},
    });
    expect(client.params.insecure).toBe(false);
    await expect(client.connect()).rejects.toThrow("HTTP 500");
    expect(requests).toContain("/api/v1/auth/session/create");
    await client.close();
  });

  it("should name the certificate in a request after the connection failed", async () => {
    const client = new Synnax({
      host: "127.0.0.1",
      port,
      ...TEST_CREDENTIALS,
      retry: { maxRetries: 0 },
      onInternalError: () => {},
    });
    await expect(client.connect()).rejects.toThrow(UntrustedCertificate);
    const err = await client.channels.retrieve(["ch"]).catch((e: unknown) => e);
    expect(DisconnectedError.matches(err)).toBe(true);
    expect(err).toHaveProperty("cause", expect.any(UntrustedCertificate));
    expect(err).toHaveProperty("cause.message", expect.stringContaining("Set caCert"));
    await client.close();
  });

  it("should name the Core and caCert when the certificate is not trusted", async () => {
    const client = new Synnax({
      host: "127.0.0.1",
      port,
      ...TEST_CREDENTIALS,
      retry: FAST_RETRY,
      onRetry: () => {},
      onInternalError: () => {},
    });
    const err = await client.connect().catch((e: unknown) => e);
    expect(UntrustedCertificate.matches(err)).toBe(true);
    expect(err).toHaveProperty(
      "message",
      `The certificate of the Core at 127.0.0.1:${port} is not trusted. Set caCert ` +
        "or SYNNAX_CLIENT_CA_CERT to the CA certificate that signed it.",
    );
    expect(err).toHaveProperty("cause.message", expect.stringMatching(/not trusted$/));
    await client.close();
  });

  it("should name the host when the certificate is for another host", async () => {
    const client = new Synnax({
      host: "localhost",
      port,
      caCert,
      ...TEST_CREDENTIALS,
      retry: FAST_RETRY,
      onRetry: () => {},
      onInternalError: () => {},
    });
    const err = await client.connect().catch((e: unknown) => e);
    expect(UntrustedCertificate.matches(err)).toBe(true);
    expect(err).toMatchObject({
      problem: "hostname",
      message:
        `The certificate of the Core at localhost:${port} is not valid for localhost. ` +
        "Connect to a host that the certificate names, or give the Core a " +
        "certificate for localhost.",
    });
    await client.close();
  });

  it("should open a transport stream through the CA certificate", async () => {
    const transport = new Transport({
      url: new url.URL({ host: "127.0.0.1", port }),
      insecure: false,
      connector: trustCA(caCert),
    });
    const stream = await transport.stream.stream("/stream", z.unknown(), z.unknown());
    stream.closeSend();
  });
});

describe("tlsProxy", () => {
  let proxy: ReturnType<typeof createHTTPServer>;
  let base: string;
  const requests: string[] = [];

  beforeAll(async () => {
    proxy = createHTTPServer((req, res) => {
      requests.push(req.url ?? "");
      res.statusCode = 500;
      res.end();
    });
    await new Promise<void>((resolve) => proxy.listen(0, "127.0.0.1", resolve));
    base = `http://127.0.0.1:${(proxy.address() as AddressInfo).port}/secret`;
  });

  beforeEach(() => {
    requests.length = 0;
  });

  afterAll(async () => {
    proxy.closeAllConnections();
    await new Promise((resolve) => proxy.close(resolve));
  });

  it("should send the requests of a client through the proxy", async () => {
    const client = new Synnax({
      host: "core.lan",
      port: 9090,
      tlsProxy: base,
      ...TEST_CREDENTIALS,
      retry: FAST_RETRY,
      onRetry: () => {},
      onInternalError: () => {},
    });
    await expect(client.connect()).rejects.toThrow("HTTP 500");
    expect(requests).toContain("/secret/core.lan/9090/api/v1/auth/session/create");
    await client.close();
  });

  it("should check a connection through the proxy", async () => {
    await connection.check({ host: "core.lan", port: 9090, tlsProxy: base });
    expect(requests).toEqual(["/secret/core.lan/9090/api/v1/connectivity/check"]);
  });

  it("should send a tokenless request through the proxy", async () => {
    const client = auth.createTokenlessClient({
      host: "core.lan",
      port: 9090,
      tlsProxy: base,
    });
    await expect(auth.retrieveMethods(client)).rejects.toThrow();
    expect(requests).toHaveLength(1);
    expect(requests[0]).toMatch(/^\/secret\/core\.lan\/9090\/api\/v1\//);
  });

  it("should reject a proxy with insecure true", () => {
    expect(
      () =>
        new Synnax({ host: "core.lan", port: 9090, insecure: true, tlsProxy: base }),
    ).toThrow("tlsProxy requires TLS; leave insecure out or set it to false");
  });

  it("should not read the TLS variables with a proxy", async () => {
    vi.stubEnv("SYNNAX_CLIENT_CA_CERT", "/missing/ca.pem");
    vi.stubEnv("SYNNAX_CLIENT_INSECURE", "true");
    onTestFinished(() => {
      vi.unstubAllEnvs();
    });
    const client = new Synnax({
      host: "core.lan",
      port: 9090,
      tlsProxy: base,
      ...TEST_CREDENTIALS,
      retry: FAST_RETRY,
      onRetry: () => {},
      onInternalError: () => {},
    });
    await expect(client.connect()).rejects.toThrow("HTTP 500");
    expect(requests).toContain("/secret/core.lan/9090/api/v1/auth/session/create");
    await client.close();
  });

  it("should fail a check through a proxy with insecure true", async () => {
    const status = await connection.check({
      host: "core.lan",
      port: 9090,
      insecure: true,
      tlsProxy: base,
    });
    expect(status.variant).toEqual("error");
    expect(requests).toEqual([]);
  });

  it("should reject a tokenless client through a proxy with insecure true", () => {
    expect(() =>
      auth.createTokenlessClient({
        host: "core.lan",
        port: 9090,
        insecure: true,
        tlsProxy: base,
      }),
    ).toThrow("tlsProxy requires TLS; leave insecure out or set it to false");
  });

  it("should reject a proxy with a CA certificate", () => {
    expect(
      () => new Synnax({ host: "core.lan", port: 9090, caCert: PEM, tlsProxy: base }),
    ).toThrow("leave caCert out with tlsProxy");
  });

  it("should reject a proxy that is not an http or https URL", () => {
    expect(
      () => new Synnax({ host: "core.lan", port: 9090, tlsProxy: "127.0.0.1:5000" }),
    ).toThrow(/tlsProxy/);
  });
});

describe("params", () => {
  it("should keep the deprecated secure as the inverse of insecure", () => {
    // A plain type for the deprecated field keeps lint from flagging each read.
    const secureOf = ({ params }: { params: { secure: boolean } }): boolean =>
      params.secure;
    const plain = createTestClient({ insecure: true });
    const tls = createTestClient({ insecure: false });
    expect(secureOf(plain)).toBe(false);
    expect(secureOf(tls)).toBe(true);
  });
});

describe("connect", () => {
  it("should await the client's first success", async () => {
    const client = createTestClient();
    const state = await client.connect();
    expect(state.variant).toEqual("success");
    expect(state.details.streamLive).toBe(true);
    await client.close();
  });

  it("should be idempotent on an already-connected client", async () => {
    const client = createTestClient();
    await client.connect();
    const state = await client.connect();
    expect(state.variant).toEqual("success");
    await client.close();
  });

  it("should reject with InvalidCredentialsError on bad credentials", async () => {
    const client = createTestClient({ password: "definitely-wrong" });
    await expect(client.connect()).rejects.toThrow(InvalidCredentialsError);
    await client.close();
  });

  it("should reject against an unreachable cluster after the retry budget", async () => {
    const client = createTestClient({ port: 9999, retry: FAST_RETRY });
    await expect(client.connect()).rejects.toSatisfy(Unreachable.matches);
    await client.close();
  });

  it("should recover from an auth failure via reauthenticate", async () => {
    const client = createTestClient({ password: "definitely-wrong" });
    await expect(client.connect()).rejects.toThrow(InvalidCredentialsError);
    expect(reasonOf(client.connection.status)).toEqual("auth");
    client.reauthenticate(TEST_CREDENTIALS);
    const state = await client.connect();
    expect(state.variant).toEqual("success");
    await client.close();
  });

  it("should recover from an auth failure by resuming another client's session", async () => {
    const other = createTestClient();
    await other.connect();
    const token = other.auth.token;
    if (token == null) throw new Error("not logged in");
    const client = createTestClient({ password: "definitely-wrong" });
    await expect(client.connect()).rejects.toThrow(InvalidCredentialsError);
    expect(reasonOf(client.connection.status)).toEqual("auth");
    client.resume(token);
    const state = await client.connect();
    expect(state.variant).toEqual("success");
    expect(client.auth.token).toEqual(token);
    expect(client.auth.session?.key).toEqual(other.auth.session?.key);
    await client.close();
    // a resumed session stays open for the client that opened it
    expect((await other.connect()).variant).toEqual("success");
    await other.close();
  });

  it("should reject bad credentials without a change stream", async () => {
    const client = createTestClient({ password: "definitely-wrong", cache: false });
    await expect(client.connect()).rejects.toThrow(InvalidCredentialsError);
    expect(reasonOf(client.connection.status)).toEqual("auth");
    await client.close();
  });

  it("should reject on timeout", async () => {
    // the backoff outlasts the timeout, so the timeout is what rejects rather
    // than an escalation to error(unreachable)
    const client = createTestClient({
      port: 9999,
      retry: { baseInterval: TimeSpan.seconds(1), scale: 1, maxRetries: 100 },
    });
    await expect(
      client.connect({ timeout: TimeSpan.milliseconds(10) }),
    ).rejects.toThrow(/timed out after/);
    await client.close();
  });

  it("should become disabled on close", async () => {
    const client = createTestClient();
    await client.connect();
    await client.close();
    expect(client.connection.status.variant).toEqual("disabled");
  });
});

describe("middleware", () => {
  it("should run the middleware on each request", async () => {
    const middleware = vi.fn<Middleware>(async (ctx, next) => await next(ctx));
    const client = createTestClient({ middleware: [middleware] });
    await client.channels.retrieve(["no-such-channel"]);
    const targets = middleware.mock.calls.map(([ctx]) => ctx.target);
    expect(targets.some((t) => t.endsWith("/channel/retrieve"))).toBe(true);
  });
});

describe("denied change stream", () => {
  it("should connect with a warning when the user cannot stream changes", async () => {
    const root = createTestClient();
    const restricted = await createTestClientWithPolicy(root, {
      name: "test",
      objects: [label.resourceID("")],
      actions: ["retrieve"],
    });
    const status = await restricted.connect();
    expect(status.variant).toEqual("warning");
    expect(status.details.streamDenied).toBe(true);
    expect(status.details.authenticated).toBe(true);
    expect(status.description).not.toEqual("");
    // the reads the user is allowed to make still work
    const created = await root.labels.create({
      name: `denied-stream ${id.create()}`,
      color: { type: "fixed", value: "#000000" },
    });
    await expect(restricted.labels.retrieve(created.key)).resolves.toMatchObject({
      key: created.key,
    });
    await restricted.close();
    await root.close();
  });
});

describe("short circuit", () => {
  it("should reject requests instantly while unreachable and heal on recovery", async () => {
    const client = createTestClient({
      port: 9999,
      retry: FAST_RETRY,
    });
    await expect(client.connect()).rejects.toThrow(Unreachable);
    expect(reasonOf(client.connection.status)).toEqual("unreachable");
    const start = performance.now();
    await expect(client.channels.retrieve(["missing"])).rejects.toThrow(
      DisconnectedError,
    );
    expect(performance.now() - start).toBeLessThan(100);
    await client.close();
  });

  it("should not short-circuit while connected", async () => {
    const client = createTestClient();
    await client.connect();
    const ch = await client.channels.create({
      name: `short_circuit_test_${Math.floor(Math.random() * 1e9)}`,
      dataType: "float32",
      virtual: true,
    });
    expect(ch.key).not.toBe(0);
    await client.close();
  });
});

describe("logout", () => {
  it.each([
    ["a password", { username: "synnax", password: "secret" }],
    ["an API key", { apiKey: "secret" }],
    ["a token", { token: "secret" }],
    ["an OpenID Connect code", { oidc: { ...CODE, code: "secret" } }],
  ])("should keep no copy of %s on the client", async (_, given) => {
    const client = new Synnax({ host: "localhost", port: 9090, ...given });
    await client.auth.logOut();
    const text = JSON.stringify(client.params, (_, v: unknown) =>
      typeof v === "bigint" ? v.toString() : v,
    );
    expect(text).not.toContain("secret");
    await client.close();
  });
});

describe("close", () => {
  // The test harness closes every client again at file end, so a spy left
  // rejecting would fail the whole suite from afterAll.
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("should not wait past the deadline for a logout the Core never answers", async () => {
    const client = createTestClient();
    await client.connect();
    vi.spyOn(client.auth, "logOut").mockReturnValue(new Promise(() => {}));
    const start = performance.now();
    await client.close();
    expect(performance.now() - start).toBeLessThan(5000);
  }, 10_000);

  it("should close the client at the end of an await using block", async () => {
    const client = createTestClient();
    {
      await using _ = client;
    }
    expect(client.connection.status.variant).toEqual("disabled");
  });

  it("should settle the connection status on disabled", async () => {
    const client = createTestClient();
    await client.connect();
    await client.close();
    expect(client.connection.status.variant).toEqual("disabled");
  });

  it("should close the connection when the cache close fails, rejecting instead of reporting internally", async () => {
    const onInternalError = vi.fn();
    const client = createTestClient({ onInternalError });
    await client.connect();
    spyOnCloseOf(client, "cache").mockRejectedValue(new Error("cache boom"));
    await expect(client.close()).rejects.toThrow(AggregateError);
    expect(client.connection.status.variant).toEqual("disabled");
    expect(onInternalError).not.toHaveBeenCalled();
  });

  it("should carry every underlying failure in the rejection", async () => {
    const client = createTestClient();
    spyOnCloseOf(client, "conn").mockRejectedValue(new Error("conn boom"));
    spyOnCloseOf(client, "cache").mockRejectedValue(new Error("cache boom"));
    const error = await client.close().then(
      () => null,
      (e: unknown) => e,
    );
    assert(error instanceof AggregateError);
    expect(
      error.errors.map((e) => {
        assert(e instanceof Error);
        return e.message;
      }),
    ).toEqual(["conn boom", "cache boom"]);
  });
});

describe("large requests", () => {
  // The Core takes 4 MiB on a route that it does not list as large.
  const value = "x".repeat(5 << 20);

  it("should send a document edit as large as the Core lists", async () => {
    const client = createTestClient();
    // The connection check brings the limits of the Core.
    await client.connect();
    const project = await client.projects.create({ name: `Large ${id.create()}` });
    const [row, column, cell] = [id.create(), id.create(), id.create()];
    const { key } = await client.tables.create({
      project: project.key,
      name: `Large ${id.create()}`,
      rows: [{ key: row, size: 36, cells: [] }],
      columns: [],
    });
    const added = table.cellZ.parse({ key: cell, config: { variant: "text", value } });
    await client.tables.dispatch(key, [
      table.addCol({
        index: 0,
        key: column,
        size: 80,
        cells: { [row]: added },
        cellTemplate: table.cellZ.parse({
          key: id.create(),
          config: { variant: "text" },
        }),
      }),
    ]);
    const { rows } = await createTestClient().tables.retrieve({ key });
    expect(rows[0].cells[0].config).toMatchObject({ variant: "text", value });
  });

  it("should export, import, delete and restore a large document", async () => {
    const client = createTestClient();
    const { key: projectKey } = await client.projects.create({
      name: `Large ${id.create()}`,
    });
    const parent = project.resourceID(projectKey);
    const created = await client.tables.create({
      project: projectKey,
      name: `Large ${id.create()}`,
      rows: [
        {
          key: id.create(),
          size: 36,
          cells: [{ key: id.create(), config: { variant: "text", value } }],
        },
      ],
      columns: [{ key: id.create(), size: 80 }],
    });
    const stream = await client.imex.export(table.resourceID(created.key), {
      encoding: "JSON",
    });
    const file = await new Response(stream).blob();
    const { key: importedKey } = await client.imex.import(file, {
      encoding: "JSON",
      filename: "Large.json",
      parent,
      renameIfTaken: true,
    });
    const change = impact.importFile(file, {
      filename: "Large.json",
      parent,
      renameIfTaken: true,
    });
    const { token } = await client.impact.plan(change);
    const applied = await client.impact.apply(change, { token });
    await client.tables.delete(created.key);
    await client.tables.create(created);
    const reader = createTestClient();
    for (const key of [created.key, importedKey, applied.records[0].key]) {
      const { rows } = await reader.tables.retrieve({ key });
      expect(rows[0].cells[0].config).toMatchObject({ variant: "text", value });
    }
  });

  it("should send a large file before the first connection check answers", async () => {
    const client = createTestClient();
    // The file is no document, so only the Core can refuse it for that reason.
    const result = client.imex.import(new Blob([" ".repeat(5 << 20)]), {
      encoding: "JSON",
      filename: "Large.json",
    });
    await expect(result).rejects.toBeInstanceOf(Error);
    await expect(result).rejects.not.toBeInstanceOf(TooLargeError);
  });

  it("should import a large project", async () => {
    const client = createTestClient();
    const { key: projectKey } = await client.projects.create({
      name: `Large ${id.create()}`,
    });
    // Random text, so the archive stays over 4 MiB.
    const random = Array.from({ length: 800_000 }, () => id.create()).join("");
    await client.tables.create({
      project: projectKey,
      name: "Large",
      rows: [
        {
          key: id.create(),
          size: 36,
          cells: [{ key: id.create(), config: { variant: "text", value: random } }],
        },
      ],
      columns: [{ key: id.create(), size: 80 }],
    });
    const { stream } = await client.projects.export(projectKey, { encoding: "JSON" });
    const archive = await new Response(stream).blob();
    expect(archive.size).toBeGreaterThan(4 << 20);
    const imported = await client.projects.import(archive, {
      filename: "Large.zip",
      renameIfTaken: true,
    });
    const [{ rows }] = await createTestClient().tables.retrieve({
      projects: [imported.key],
    });
    expect(rows[0].cells[0].config).toMatchObject({ value: random });
  });

  it("should refuse a request of the same size to another route", async () => {
    const client = createTestClient();
    await client.connect();
    const create = client.projects.create({ name: value });
    await expect(create).rejects.toBeInstanceOf(TooLargeError);
    await expect(create).rejects.toHaveProperty("cause", expect.any(RequestTooLarge));
  });
});
