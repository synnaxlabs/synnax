// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import {
  createServer as createHTTPServer,
  type IncomingMessage,
  type RequestListener,
  type Server as HTTPServer,
} from "node:http";
import { createServer, type Server } from "node:https";
import { type AddressInfo, connect, type Socket } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Duplex } from "node:stream";
import { type SecureContextOptions, TLSSocket } from "node:tls";

import { binary, sleep, TimeSpan, url } from "@synnaxlabs/x";
import {
  afterAll,
  afterEach,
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

import {
  type Connector,
  defaultConnector,
  HTTPClient,
  KeyExchangeRefused,
  RequiresTLS,
  trustCA,
  unaryWithBreaker,
  Unreachable,
  UntrustedCertificate,
  viaTLSProxy,
  WebSocketClient,
} from "@/index";

const messageZ = z.object({ message: z.string() });

// The Bun defaults, then MLKEM1024.
const BUN_GROUPS = "X25519MLKEM768:X25519:P-256:P-384:MLKEM1024";

const KEY_ARGS = "-newkey rsa:2048 -nodes -days 1";

// Returns the options of the contexts that trust certificates. The others probe the
// key exchange groups of the runtime.
const trustingContexts = (
  calls: Array<[options?: SecureContextOptions]>,
): SecureContextOptions[] =>
  calls.flatMap(([options]) => (options?.ca == null ? [] : [options]));

// An argument that follows the others can have a space.
const openssl = (dir: string, args: string, ...rest: string[]): void => {
  execFileSync("openssl", [...args.split(" "), ...rest], {
    cwd: dir,
    stdio: "ignore",
  });
};

// Writes a test CA and returns its PEM text.
const createCA = (dir: string, name: string): string => {
  openssl(
    dir,
    `req -x509 ${KEY_ARGS} -keyout ${name}.key -out ${name}.crt -subj /CN=${name}`,
  );
  return readFileSync(join(dir, `${name}.crt`), "utf8");
};

// Writes a test CA and a certificate for 127.0.0.1 and localhost that the CA signs.
const createCertificates = (dir: string): void => {
  createCA(dir, "ca");
  openssl(
    dir,
    `req ${KEY_ARGS} -keyout server.key -out server.csr -subj /CN=127.0.0.1`,
  );
  writeFileSync(join(dir, "ext.cnf"), "subjectAltName=IP:127.0.0.1,DNS:localhost\n");
  openssl(
    dir,
    "x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial " +
      "-out server.crt -days 1 -extfile ext.cnf",
  );
};

// Writes the certificates of a Core whose CA a new one replaces: old.crt, new.crt,
// cross.crt, which is the key of the new CA signed by the old one, and node.crt, which
// the new CA signs for 127.0.0.1. Both CAs have the same name.
const replaceCA = (dir: string): void => {
  const ids = "subjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid\n";
  writeFileSync(join(dir, "ca.cnf"), `${ids}basicConstraints=critical,CA:TRUE\n`);
  writeFileSync(join(dir, "node.cnf"), `${ids}subjectAltName=IP:127.0.0.1\n`);
  const request = (name: string, subject: string): void =>
    openssl(dir, `req ${KEY_ARGS} -keyout ${name}.key -out ${name}.csr -subj`, subject);
  const sign = (name: string, issuer: string, out: string, kind: string): void =>
    openssl(
      dir,
      `x509 -req -in ${name}.csr -CA ${issuer}.crt -CAkey ${issuer}.key ` +
        `-CAcreateserial -out ${out}.crt -days 1 -extfile ${kind}.cnf`,
    );
  for (const name of ["old", "new"]) {
    request(name, "/CN=Synnax CA");
    openssl(
      dir,
      `x509 -req -in ${name}.csr -signkey ${name}.key -out ${name}.crt -days 1 ` +
        "-extfile ca.cnf",
    );
  }
  sign("new", "old", "cross", "ca");
  request("node", "/CN=Synnax Node");
  sign("node", "new", "node", "node");
  sign("node", "old", "old-node", "node");
};

const alpnProtocol = (req: IncomingMessage): string | false | null =>
  req.socket instanceof TLSSocket ? req.socket.alpnProtocol : null;

describe("a replaced CA", () => {
  let dir: string;
  beforeAll(() => {
    dir = mkdtempSync(join(tmpdir(), "freighter-replaced-ca-"));
    replaceCA(dir);
  });
  afterAll(() => rmSync(dir, { recursive: true }));

  const read = (names: string[]): string =>
    names.map((name) => readFileSync(join(dir, `${name}.crt`), "utf8")).join("");

  // Sends a request, with trust in some CAs, to a server that sends the chain.
  const send = async (trusted: string[], chain: string[]) => {
    const key = readFileSync(join(dir, "node.key"));
    const server = createServer({ key, cert: read(chain) }, (req, res) => {
      res.setHeader("Content-Type", "application/json");
      req.pipe(res);
    });
    onTestFinished(() => {
      server.closeAllConnections();
      server.close();
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const { port } = server.address() as AddressInfo;
    const client = new HTTPClient({
      endpoint: new url.URL({ host: "127.0.0.1", port }),
      codec: binary.JSON_CODEC,
      secure: true,
      connector: trustCA(read(trusted)),
    });
    return await client.send("/", { message: "hi" }, messageZ, messageZ);
  };

  it.each([
    ["the old CA of two", ["old", "new"], ["old-node", "old"]],
    ["the new CA of two", ["old", "new"], ["node", "new"]],
    ["a new CA that the old one signed", ["old"], ["node", "cross", "old", "new"]],
    ["the new CA of a cross-signed chain", ["new"], ["node", "cross", "old", "new"]],
  ])("should trust %s", async (_, trusted, chain) => {
    await expect(send(trusted, chain)).resolves.toEqual({ message: "hi" });
  });

  it("should refuse a new CA that the old one did not sign", async () => {
    await expect(send(["old"], ["node", "old", "new"])).rejects.toSatisfy((e) =>
      UntrustedCertificate.matches(e),
    );
  });
});

describe("trustCA", () => {
  let dir: string;
  let ca: string;
  let server: Server;
  let wss: WebSocketServer;
  let endpoint: url.URL;
  let request: IncomingMessage | undefined;
  let upgrade: IncomingMessage | undefined;
  let protocols: Array<string | false | null> = [];

  beforeAll(async () => {
    dir = mkdtempSync(join(tmpdir(), "freighter-ca-"));
    createCertificates(dir);
    ca = readFileSync(join(dir, "ca.crt"), "utf8");
    server = createServer(
      {
        key: readFileSync(join(dir, "server.key")),
        cert: readFileSync(join(dir, "server.crt")),
        // The server picks HTTP/2 when the client offers it, as a proxy in front of the
        // Core can. This server serves only HTTP/1.1.
        ALPNProtocols: ["h2", "http/1.1"],
      },
      (req, res) => {
        protocols.push(alpnProtocol(req));
        request = req;
        res.setHeader("Content-Type", "application/json");
        req.pipe(res);
      },
    );
    wss = new WebSocketServer({ server });
    wss.on("connection", (ws, req) => {
      upgrade = req;
      protocols.push(alpnProtocol(req));
      ws.send(Buffer.from(JSON.stringify({ type: "open" })));
      ws.send(
        Buffer.from(JSON.stringify({ type: "data", payload: { message: "hi" } })),
      );
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const { port } = server.address() as AddressInfo;
    endpoint = new url.URL({ host: "127.0.0.1", port });
  });

  afterAll(async () => {
    wss.clients.forEach((ws) => ws.terminate());
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
    rmSync(dir, { recursive: true });
  });

  const httpClient = () =>
    new HTTPClient({
      endpoint,
      codec: binary.JSON_CODEC,
      secure: true,
      connector: trustCA(ca),
    });

  it("should send a request to a server that the CA signs", async () => {
    const res = await httpClient().send("/", { message: "hi" }, messageZ, messageZ);
    expect(res).toEqual({ message: "hi" });
  });

  it("should upload a Blob to a server that the CA signs", async () => {
    const body = new Blob([JSON.stringify({ message: "hi" })]);
    const res = await httpClient().upload("/", body, { encoding: "JSON" }, messageZ);
    expect(res).toEqual({ message: "hi" });
    // A Core refuses a large upload that declares no length.
    expect(request?.headers["content-length"]).toBe(String(body.size));
  });

  it("should download from a server that the CA signs", async () => {
    const stream = await httpClient().download("/", { message: "hi" }, messageZ, {
      encoding: "JSON",
    });
    expect(await new Response(stream).json()).toEqual({ message: "hi" });
  });

  it("should open a stream to a server that the CA signs", async () => {
    const client = new WebSocketClient({
      endpoint,
      codec: binary.JSON_CODEC,
      secure: true,
      connector: trustCA(ca),
    });
    client.use(async (ctx, next) => {
      ctx.params.Authorization = "Bearer test-token";
      return await next(ctx);
    });
    const stream = await client.stream("/", messageZ, messageZ);
    expect(await stream.receive()).toEqual({ message: "hi" });
    stream.closeSend();
    expect(upgrade?.headers.authorization).toEqual("Bearer test-token");
    expect(upgrade?.url).not.toContain("test-token");
  });

  it("should connect over HTTP/1.1 when the server prefers HTTP/2", async () => {
    protocols = [];
    await httpClient().send("/", { message: "hi" }, messageZ, messageZ);
    const client = new WebSocketClient({
      endpoint,
      codec: binary.JSON_CODEC,
      secure: true,
      connector: trustCA(ca),
    });
    const stream = await client.stream("/", messageZ, messageZ);
    expect(await stream.receive()).toEqual({ message: "hi" });
    stream.closeSend();
    expect(protocols).toEqual(["http/1.1", "http/1.1"]);
  });

  it("should reject a request without the CA as an untrusted certificate", async () => {
    const client = new HTTPClient({ endpoint, codec: binary.JSON_CODEC, secure: true });
    const err = await client.send("/", { message: "" }, messageZ, messageZ).then(
      () => null,
      (e: unknown) => e,
    );
    expect(UntrustedCertificate.matches(err)).toBe(true);
    expect(err).toHaveProperty(
      "message",
      `The certificate of https://${endpoint.host}:${endpoint.port} is not trusted`,
    );
  });

  it("should reject a stream without the CA", async () => {
    const client = new WebSocketClient({
      endpoint,
      codec: binary.JSON_CODEC,
      secure: true,
    });
    // Node hides the TLS cause of a failed WebSocket dial.
    const err = await client.stream("/", messageZ, messageZ).then(
      () => null,
      (e: unknown) => e,
    );
    expect(Unreachable.matches(err)).toBe(true);
    expect(err).toHaveProperty("message", expect.stringContaining("certificate"));
  });

  it("should throw Unreachable when a stream cannot connect", async () => {
    const client = new WebSocketClient({
      // No server gets port 2 when it listens on port 0, so nothing takes it.
      endpoint: new url.URL({ host: "127.0.0.1", port: 2 }),
      codec: binary.JSON_CODEC,
      connector: trustCA(ca),
    });
    const err = await client.stream("/", messageZ, messageZ).then(
      () => null,
      (e: unknown) => e,
    );
    expect(Unreachable.matches(err)).toBe(true);
  });

  it("should build the TLS context once, not for each connection", async () => {
    const tls = process.getBuiltinModule("node:tls");
    const create = vi.spyOn(tls, "createSecureContext");
    onTestFinished(() => create.mockRestore());
    const connector = trustCA(ca);
    const client = new WebSocketClient({
      endpoint,
      codec: binary.JSON_CODEC,
      secure: true,
      connector,
    });
    for (let i = 0; i < 3; i++) {
      const stream = await client.stream("/", messageZ, messageZ);
      expect(await stream.receive()).toEqual({ message: "hi" });
      stream.closeSend();
    }
    // One context trusts the CA for the Core, and one trusts the defaults for a proxy.
    expect(trustingContexts(create.mock.calls)).toHaveLength(2);
  });

  describe("with the CA in the system certificate store", () => {
    beforeAll(() => {
      const tls = process.getBuiltinModule("node:tls");
      const getCACertificates: typeof tls.getCACertificates = (type) =>
        type === "system" ? [ca] : tls.getCACertificates(type);
      const getBuiltinModule = process.getBuiltinModule.bind(process);
      vi.spyOn(process, "getBuiltinModule").mockImplementation((id: string) =>
        id === "node:tls" ? { ...tls, getCACertificates } : getBuiltinModule(id),
      );
    });

    afterAll(() => {
      vi.restoreAllMocks();
    });

    it("should send a request without the CA", async () => {
      const client = new HTTPClient({
        endpoint,
        codec: binary.JSON_CODEC,
        secure: true,
      });
      const res = await client.send("/", { message: "hi" }, messageZ, messageZ);
      expect(res).toEqual({ message: "hi" });
    });

    it("should trust only the caCert, not the system store", async () => {
      const client = new HTTPClient({
        endpoint,
        codec: binary.JSON_CODEC,
        secure: true,
        connector: trustCA(createCA(dir, "other")),
      });
      const err = await client.send("/", { message: "" }, messageZ, messageZ).then(
        () => null,
        (e: unknown) => e,
      );
      expect(UntrustedCertificate.matches(err)).toBe(true);
    });

    it("should open a stream without the CA", async () => {
      const client = new WebSocketClient({
        endpoint,
        codec: binary.JSON_CODEC,
        secure: true,
      });
      const stream = await client.stream("/", messageZ, messageZ);
      expect(await stream.receive()).toEqual({ message: "hi" });
      stream.closeSend();
    });
  });

  // The second list is the groups of a Core in cnsa2 mode.
  describe.each(["X25519MLKEM768", "SecP384r1MLKEM1024:MLKEM1024"])(
    "with a server that offers only %s",
    (groups) => {
      let limited: Server;
      let limitedWSS: WebSocketServer;
      let limitedEndpoint: url.URL;

      beforeAll(async () => {
        limited = createServer(
          {
            key: readFileSync(join(dir, "server.key")),
            cert: readFileSync(join(dir, "server.crt")),
            ecdhCurve: groups,
          },
          (req, res) => {
            res.setHeader("Content-Type", "application/json");
            req.pipe(res);
          },
        );
        limitedWSS = new WebSocketServer({ server: limited });
        limitedWSS.on("connection", (ws) => {
          ws.send(Buffer.from(JSON.stringify({ type: "open" })));
        });
        await new Promise<void>((resolve) => limited.listen(0, "127.0.0.1", resolve));
        const address = limited.address();
        if (address == null || typeof address === "string")
          throw new Error("the server has no TCP address");
        limitedEndpoint = new url.URL({ host: "127.0.0.1", port: address.port });
      });

      afterAll(async () => {
        limitedWSS.clients.forEach((ws) => ws.terminate());
        limited.closeAllConnections();
        await new Promise((resolve) => limited.close(resolve));
      });

      it("should negotiate a group for a request", async () => {
        const client = new HTTPClient({
          endpoint: limitedEndpoint,
          codec: binary.JSON_CODEC,
          secure: true,
          connector: trustCA(ca),
        });
        const res = await client.send("/", { message: "hi" }, messageZ, messageZ);
        expect(res).toEqual({ message: "hi" });
      });

      it("should negotiate a group for a stream", async () => {
        const client = new WebSocketClient({
          endpoint: limitedEndpoint,
          codec: binary.JSON_CODEC,
          secure: true,
          connector: trustCA(ca),
        });
        const stream = await client.stream("/", messageZ, messageZ);
        stream.closeSend();
      });
    },
  );

  describe("key exchange groups in Node", () => {
    afterEach(() => {
      vi.restoreAllMocks();
      vi.unstubAllGlobals();
    });

    // Returns the ecdhCurve that the connector gives to createSecureContext.
    const ecdhCurveOf = async (
      openssl: string,
      defaultCurve = "auto",
      configured?: string,
      failProbe = false,
    ): Promise<unknown> => {
      const nodeTLS = process.getBuiltinModule("node:tls");
      // A context without ecdhCurve gets the configured groups, as from an OpenSSL
      // configuration.
      const createSecureContext = vi.fn((options?: SecureContextOptions) =>
        nodeTLS.createSecureContext(
          options?.ecdhCurve == null && configured != null
            ? { ...options, ecdhCurve: configured }
            : options,
        ),
      );
      const getBuiltinModule = process.getBuiltinModule.bind(process);
      // A probe that fails before it writes, as with no usable cipher.
      const connect = failProbe
        ? () => {
            const socket = new TLSSocket(new Duplex({ read: () => {} }));
            setImmediate(() => socket.emit("error", new Error("no ciphers")));
            return socket;
          }
        : nodeTLS.connect;
      const tls = {
        ...nodeTLS,
        DEFAULT_ECDH_CURVE: defaultCurve,
        createSecureContext,
        connect,
      };
      vi.spyOn(process, "getBuiltinModule").mockImplementation((id: string) =>
        id === "node:tls" ? tls : getBuiltinModule(id),
      );
      const versions = { ...process.versions, openssl };
      vi.stubGlobal(
        "process",
        Object.create(process, { versions: { value: versions } }),
      );
      await trustCA(ca).ready?.();
      return trustingContexts(createSecureContext.mock.calls)[0]?.ecdhCurve;
    };

    it.each(["3.5.0", "3.5.0+quic", "4.0.0"])(
      "should add the CNSA 2.0 groups with OpenSSL %s",
      async (openssl) => {
        expect(await ecdhCurveOf(openssl)).toBe(
          "DEFAULT:?SecP384r1MLKEM1024:?MLKEM1024",
        );
      },
    );

    it.each(["3.0.13", "3.4.1+quic"])(
      "should keep the defaults with OpenSSL %s",
      async (openssl) => {
        expect(await ecdhCurveOf(openssl)).toBeUndefined();
      },
    );

    it("should keep the groups in tls.DEFAULT_ECDH_CURVE", async () => {
      expect(await ecdhCurveOf("3.5.0", "X25519")).toBeUndefined();
    });

    it("should keep the groups of an OpenSSL configuration", async () => {
      expect(await ecdhCurveOf("3.5.0", "auto", "X25519:P-256")).toBeUndefined();
    });

    it("should keep the defaults when a probe fails", async () => {
      expect(await ecdhCurveOf("3.5.0", "auto", undefined, true)).toBeUndefined();
    });
  });

  describe("in a Node.js whose OpenSSL has no ML-KEM", () => {
    let cnsa2: Server;
    let cnsa2Endpoint: url.URL;

    beforeAll(async () => {
      cnsa2 = createServer(
        {
          key: readFileSync(join(dir, "server.key")),
          cert: readFileSync(join(dir, "server.crt")),
          ecdhCurve: "SecP384r1MLKEM1024:MLKEM1024",
        },
        (_, res) => res.end(),
      );
      await new Promise<void>((resolve) => cnsa2.listen(0, "127.0.0.1", resolve));
      const { port } = cnsa2.address() as AddressInfo;
      cnsa2Endpoint = new url.URL({ host: "127.0.0.1", port });
    });

    afterAll(async () => {
      cnsa2.closeAllConnections();
      await new Promise((resolve) => cnsa2.close(resolve));
    });

    afterEach(() => {
      vi.unstubAllGlobals();
    });

    // Returns a connector that offers only the groups of OpenSSL 3.0.
    const oldOpenSSL = async (connect: () => Connector): Promise<Connector> => {
      const versions = { ...process.versions, openssl: "3.0.13" };
      vi.stubGlobal(
        "process",
        Object.create(process, { versions: { value: versions } }),
      );
      const connector = connect();
      await connector.ready?.();
      vi.unstubAllGlobals();
      return connector;
    };

    const sendTo = async (target: url.URL, connector: Connector): Promise<unknown> =>
      await new HTTPClient({
        endpoint: target,
        codec: binary.JSON_CODEC,
        secure: true,
        connector,
      })
        .send("/", { message: "" }, messageZ, messageZ)
        .then(
          () => null,
          (e: unknown) => e,
        );

    it("should name the missing groups when a cnsa2 Core refuses the handshake", async () => {
      const err = await sendTo(cnsa2Endpoint, await oldOpenSSL(() => trustCA(ca)));
      expect(KeyExchangeRefused.matches(err)).toBe(true);
      expect(err).toHaveProperty(
        "message",
        `https://${cnsa2Endpoint.host}:${cnsa2Endpoint.port} refused the TLS key ` +
          "exchange. The Core may accept only the CNSA 2.0 groups " +
          "SecP384r1MLKEM1024 and MLKEM1024. This Node.js links OpenSSL 3.0.13, " +
          "which has no ML-KEM groups. Use a Node.js that links OpenSSL 3.5 or " +
          "later, such as Node.js 22.20.0 or 24.5.0",
      );
    });

    it("should not retry a refused handshake", async () => {
      const client = unaryWithBreaker(
        new HTTPClient({
          endpoint: cnsa2Endpoint,
          codec: binary.JSON_CODEC,
          secure: true,
          connector: await oldOpenSSL(() => defaultConnector()),
        }),
        { maxRetries: 3, baseInterval: TimeSpan.milliseconds(1) },
        () => expect.unreachable("the breaker retried the request"),
      );
      await expect(
        client.send("/", { message: "" }, messageZ, messageZ),
      ).rejects.toSatisfy(KeyExchangeRefused.matches);
    });

    it("should keep the error of another TLS failure", async () => {
      const err = await sendTo(endpoint, await oldOpenSSL(() => defaultConnector()));
      expect(UntrustedCertificate.matches(err)).toBe(true);
    });

    it("should not name the groups with OpenSSL 3.5 or later", () => {
      const versions = { ...process.versions, openssl: "3.5.0" };
      vi.stubGlobal(
        "process",
        Object.create(process, { versions: { value: versions } }),
      );
      expect(trustCA(ca).missingGroups).toBeUndefined();
    });
  });

  it("should throw in a browser", () => {
    vi.stubGlobal("process", undefined);
    onTestFinished(() => {
      vi.unstubAllGlobals();
    });
    expect(() => trustCA(ca)).toThrow("browser");
  });

  // The smoke test of the client covers the TLS of a real Deno.
  describe("in Deno", () => {
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    it("should give one HTTP client with the CA to fetch and WebSocket", async () => {
      const client = {};
      const createHttpClient = vi.fn(() => client);
      vi.stubGlobal("Deno", { createHttpClient });
      const fetch = vi.fn(async () => new Response("ok"));
      vi.stubGlobal("fetch", fetch);
      const opened = vi.fn();
      class FakeWebSocket {
        constructor(url: string, { headers, client }: Record<string, unknown>) {
          opened(url, { headers, client });
        }
      }
      vi.stubGlobal("WebSocket", FakeWebSocket);
      const connector = trustCA(ca);
      const init = { method: "POST", body: new Uint8Array(), headers: {} };
      await connector.fetch("https://127.0.0.1", init);
      const headers = { Authorization: "Bearer token" };
      await connector.dial("wss://127.0.0.1", headers);
      expect(createHttpClient).toHaveBeenCalledExactlyOnceWith({ caCerts: [ca] });
      expect(fetch).toHaveBeenCalledWith("https://127.0.0.1", { ...init, client });
      expect(opened).toHaveBeenCalledWith("wss://127.0.0.1", { headers, client });
    });

    it("should name the minimum version when the WebSocket ignores the CA", async () => {
      vi.stubGlobal("Deno", { createHttpClient: () => ({}) });
      const close = vi.fn();
      class OldWebSocket {
        close = close;
      }
      vi.stubGlobal("WebSocket", OldWebSocket);
      await expect(trustCA(ca).dial("wss://127.0.0.1", {})).rejects.toThrow(
        "A stream with a CA certificate needs Deno 2.5.1 or later",
      );
      expect(close).toHaveBeenCalledOnce();
    });
  });

  describe("in Bun", () => {
    afterEach(() => {
      vi.unstubAllGlobals();
      vi.restoreAllMocks();
    });

    it("should keep the defaults when the runtime lacks a group", async () => {
      vi.stubGlobal("Bun", {});
      const nodeTLS = process.getBuiltinModule("node:tls");
      const createSecureContext = () => {
        throw new Error("Failed to set ECDH curve");
      };
      const getBuiltinModule = process.getBuiltinModule.bind(process);
      vi.spyOn(process, "getBuiltinModule").mockImplementation((id: string) =>
        id === "node:tls" ? { ...nodeTLS, createSecureContext } : getBuiltinModule(id),
      );
      const fetch = vi.fn(async () => new Response("ok"));
      vi.stubGlobal("fetch", fetch);
      const init = { method: "POST", body: new Uint8Array(), headers: {} };
      await trustCA(ca).fetch("https://127.0.0.1", init);
      expect(fetch).toHaveBeenCalledWith("https://127.0.0.1", {
        ...init,
        tls: { ca: [ca] },
      });
    });

    it("should give the CA and the key exchange groups to fetch", async () => {
      vi.stubGlobal("Bun", {});
      const fetch = vi.fn(async () => new Response("ok"));
      vi.stubGlobal("fetch", fetch);
      const init = { method: "POST", body: new Uint8Array(), headers: {} };
      await trustCA(ca).fetch("https://127.0.0.1", init);
      expect(fetch).toHaveBeenCalledWith("https://127.0.0.1", {
        ...init,
        tls: { ecdhCurve: BUN_GROUPS, ca: [ca] },
      });
    });

    it("should give the key exchange groups to fetch without a CA", async () => {
      vi.stubGlobal("Bun", {});
      const fetch = vi.fn(async () => new Response("ok"));
      vi.stubGlobal("fetch", fetch);
      const init = { method: "POST", body: new Uint8Array(), headers: {} };
      await defaultConnector().fetch("https://127.0.0.1", init);
      expect(fetch).toHaveBeenCalledWith("https://127.0.0.1", {
        ...init,
        tls: { ecdhCurve: BUN_GROUPS },
      });
    });

    it("should give the CA and the key exchange groups to a WebSocket", async () => {
      vi.stubGlobal("Bun", {});
      const args: unknown[] = [];
      class FakeWebSocket {
        constructor(...a: unknown[]) {
          args.push(...a);
        }
      }
      vi.stubGlobal("WebSocket", FakeWebSocket);
      const headers = { Authorization: "Bearer token" };
      await trustCA(ca).dial("wss://127.0.0.1", headers);
      expect(args).toEqual([
        "wss://127.0.0.1",
        { headers, tls: { ecdhCurve: BUN_GROUPS, ca: [ca] } },
      ]);
    });
  });
});

describe("default connector", () => {
  // The Core closes a connection after two minutes idle and sends no Keep-Alive header,
  // so the client keeps its own idle timeout.
  const CORE_IDLE_TIMEOUT = TimeSpan.minutes(2);
  // Undici's default idle timeout is 4 s, on a native timer.
  const PAST_CLIENT_IDLE_TIMEOUT = TimeSpan.milliseconds(4500);
  let server: HTTPServer;
  let client: HTTPClient;
  let connections = 0;

  const send = async (): Promise<void> => {
    const res = await client.send("/", { message: "hi" }, messageZ, messageZ);
    expect(res).toEqual({ message: "hi" });
  };

  beforeAll(async () => {
    server = createHTTPServer((req, res) => {
      res.setHeader("Content-Type", "application/json");
      req.pipe(res);
    });
    server.keepAliveTimeout = 0;
    server.on("connection", (socket) => {
      connections++;
      socket.setTimeout(CORE_IDLE_TIMEOUT.milliseconds, () => socket.destroy());
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const { port } = server.address() as AddressInfo;
    client = new HTTPClient({
      endpoint: new url.URL({ host: "127.0.0.1", port }),
      codec: binary.JSON_CODEC,
    });
  });

  afterAll(async () => {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  });

  it("should drop an idle socket long before the Core closes it", async () => {
    await send();
    // A socket returns to the pool shortly after its response ends.
    await sleep.sleep(TimeSpan.milliseconds(100));
    await send();
    expect(connections).toBe(1);
    await sleep.sleep(PAST_CLIENT_IDLE_TIMEOUT);
    await send();
    expect(connections).toBe(2);
  }, 10_000);
});

describe("connector setup", () => {
  it("should set up before the first connection", async () => {
    const tls = process.getBuiltinModule("node:tls");
    const create = vi.spyOn(tls, "createSecureContext");
    onTestFinished(() => create.mockRestore());
    const connector = defaultConnector();
    await connector.ready?.();
    expect(trustingContexts(create.mock.calls)).toHaveLength(1);
  });

  it("should report a failed setup from ready", async () => {
    const tls = process.getBuiltinModule("node:tls");
    const create = vi.spyOn(tls, "createSecureContext").mockImplementation(() => {
      throw new Error("no context");
    });
    onTestFinished(() => create.mockRestore());
    const connector = defaultConnector();
    await expect(connector.ready?.()).rejects.toThrow("no context");
  });

  describe("in a page with Node.js APIs", () => {
    beforeEach(() => vi.stubGlobal("document", {}));
    afterEach(() => vi.unstubAllGlobals());

    it("should not set up a Node.js connection", async () => {
      const tls = process.getBuiltinModule("node:tls");
      const create = vi.spyOn(tls, "createSecureContext");
      onTestFinished(() => create.mockRestore());
      const connector = defaultConnector();
      expect(connector.ready).toBeUndefined();
      expect(create).not.toHaveBeenCalled();
    });

    it("should not trust a CA certificate", () => {
      expect(() => trustCA("ca")).toThrow("A browser cannot trust a CA certificate");
    });
  });
});

const echo: RequestListener = (req, res) => {
  res.setHeader("Content-Type", "application/json");
  req.pipe(res);
};

const serveStreams = (server: HTTPServer | Server): WebSocketServer => {
  const wss = new WebSocketServer({ server });
  wss.on("connection", (ws) => {
    ws.send(Buffer.from(JSON.stringify({ type: "open" })));
    ws.send(Buffer.from(JSON.stringify({ type: "data", payload: { message: "hi" } })));
  });
  return wss;
};

const listen = async (server: HTTPServer | Server): Promise<number> => {
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  if (address == null || typeof address === "string")
    throw new Error("server has no port");
  return address.port;
};

describe("proxies", () => {
  let dir: string;
  let ca: string;
  let plain: HTTPServer;
  let tls: Server;
  let proxy: HTTPServer;
  let tlsProxy: Server;
  let plainEndpoint: url.URL;
  let tlsEndpoint: url.URL;
  let tunnels: string[];
  // Servers do not close upgraded or tunneled sockets.
  const sockets: Socket[] = [];
  let proxyURL: string;
  let tlsProxyURL: string;
  let refusal: string | null;

  beforeAll(async () => {
    dir = mkdtempSync(join(tmpdir(), "freighter-proxy-"));
    createCertificates(dir);
    ca = readFileSync(join(dir, "ca.crt"), "utf8");
    plain = createHTTPServer(echo);
    serveStreams(plain);
    tls = createServer(
      {
        key: readFileSync(join(dir, "server.key")),
        cert: readFileSync(join(dir, "server.crt")),
      },
      echo,
    );
    serveStreams(tls);
    const tunnel = (req: IncomingMessage, socket: Duplex, head: Buffer): void => {
      const target = new URL(`http://${req.url}`);
      tunnels.push(target.port);
      if (refusal != null) {
        socket.end(`HTTP/1.1 ${refusal}\r\n\r\n`);
        return;
      }
      const upstream = connect(Number(target.port), target.hostname, () => {
        socket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
        upstream.write(head);
        upstream.pipe(socket);
        socket.pipe(upstream);
      });
      sockets.push(upstream);
      upstream.on("error", () => socket.end("HTTP/1.1 502 Bad Gateway\r\n\r\n"));
      socket.on("error", () => upstream.destroy());
    };
    proxy = createHTTPServer((_, res) => res.writeHead(502).end());
    proxy.on("connect", tunnel);
    tlsProxy = createServer(
      {
        key: readFileSync(join(dir, "server.key")),
        cert: readFileSync(join(dir, "server.crt")),
      },
      (_, res) => res.writeHead(502).end(),
    );
    tlsProxy.on("connect", tunnel);
    for (const server of [plain, tls, proxy, tlsProxy])
      server.on("connection", (socket: Socket) => sockets.push(socket));
    plainEndpoint = new url.URL({ host: "127.0.0.1", port: await listen(plain) });
    tlsEndpoint = new url.URL({ host: "127.0.0.1", port: await listen(tls) });
    proxyURL = `http://127.0.0.1:${await listen(proxy)}`;
    // Node rejects an IP address as the TLS server name of the proxy.
    tlsProxyURL = `https://localhost:${await listen(tlsProxy)}`;
    vi.stubEnv("HTTP_PROXY", proxyURL);
    vi.stubEnv("HTTPS_PROXY", proxyURL);
    // Undici reads the lowercase variables first.
    for (const name of ["http_proxy", "https_proxy", "no_proxy"])
      vi.stubEnv(name, undefined);
  });

  afterAll(async () => {
    vi.unstubAllEnvs();
    sockets.forEach((socket) => socket.destroy());
    await Promise.all(
      [plain, tls, proxy, tlsProxy].map(
        async (server) => await new Promise((resolve) => server.close(resolve)),
      ),
    );
    rmSync(dir, { recursive: true });
  });

  beforeEach(() => {
    tunnels = [];
    refusal = null;
    vi.stubEnv("HTTP_PROXY", proxyURL);
    vi.stubEnv("http_proxy", undefined);
    vi.stubEnv("NO_PROXY", "");
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  const sendAndStream = async (secure: boolean, caCert?: string): Promise<void> => {
    const endpoint = secure ? tlsEndpoint : plainEndpoint;
    const connector = caCert == null ? undefined : trustCA(caCert);
    const config = { endpoint, codec: binary.JSON_CODEC, secure, connector };
    const res = await new HTTPClient(config).send(
      "/",
      { message: "hi" },
      messageZ,
      messageZ,
    );
    expect(res).toEqual({ message: "hi" });
    const stream = await new WebSocketClient(config).stream("/", messageZ, messageZ);
    expect(await stream.receive()).toEqual({ message: "hi" });
    stream.closeSend();
  };

  it("should send requests and streams through the proxy", async () => {
    await sendAndStream(false);
    const port = plainEndpoint.port.toString();
    expect(tunnels).toEqual([port, port]);
  });

  it("should send requests and streams through the proxy with a CA", async () => {
    await sendAndStream(true, ca);
    const port = tlsEndpoint.port.toString();
    expect(tunnels).toEqual([port, port]);
  });

  it.each(["502 Bad Gateway", "503 Service Unavailable", "504 Gateway Timeout"])(
    "should throw Unreachable when the proxy cannot reach the target: %s",
    async (status) => {
      refusal = status;
      const client = new HTTPClient({
        endpoint: plainEndpoint,
        codec: binary.JSON_CODEC,
      });
      const err = await client.send("/", { message: "hi" }, messageZ, messageZ).then(
        () => null,
        (e: unknown) => e,
      );
      expect(err).toBeInstanceOf(Unreachable);
      expect(err).toHaveProperty("delivered", false);
      expect(tunnels).toEqual([plainEndpoint.port.toString()]);
    },
  );

  it("should not throw Unreachable when the proxy needs authentication", async () => {
    refusal = "407 Proxy Authentication Required";
    const client = new HTTPClient({
      endpoint: plainEndpoint,
      codec: binary.JSON_CODEC,
    });
    const err = await client.send("/", { message: "hi" }, messageZ, messageZ).then(
      () => null,
      (e: unknown) => e,
    );
    expect(err).toBeInstanceOf(TypeError);
    expect(Unreachable.matches(err)).toBe(false);
  });

  describe("with a proxy that closes the connection without an answer", () => {
    let attempts: number;

    beforeEach(async () => {
      attempts = 0;
      const dropping = createHTTPServer();
      dropping.on("connect", (_, socket: Duplex) => {
        attempts++;
        socket.destroy();
      });
      vi.stubEnv("HTTP_PROXY", `http://127.0.0.1:${await listen(dropping)}`);
      onTestFinished(() => {
        dropping.close();
      });
    });

    it("should throw Unreachable for a request that was not delivered", async () => {
      const client = new HTTPClient({
        endpoint: plainEndpoint,
        codec: binary.JSON_CODEC,
      });
      const err = await client.send("/", { message: "hi" }, messageZ, messageZ).then(
        () => null,
        (e: unknown) => e,
      );
      expect(err).toBeInstanceOf(Unreachable);
      expect(err).toHaveProperty("delivered", false);
      expect(attempts).toBe(1);
    });

    it("should let the breaker retry the request", async () => {
      const http = new HTTPClient({
        endpoint: plainEndpoint,
        codec: binary.JSON_CODEC,
      });
      const client = unaryWithBreaker(
        http,
        { maxRetries: 2, baseInterval: TimeSpan.milliseconds(1) },
        () => {},
      );
      await expect(
        client.send("/", { message: "hi" }, messageZ, messageZ),
      ).rejects.toThrow(Unreachable);
      expect(attempts).toBe(3);
    });

    it("should throw Unreachable for a stream", async () => {
      const client = new WebSocketClient({
        endpoint: plainEndpoint,
        codec: binary.JSON_CODEC,
      });
      await expect(client.stream("/", messageZ, messageZ)).rejects.toThrow(Unreachable);
      expect(attempts).toBe(1);
    });
  });

  it("should name a proxy variable that is not a valid URL", () => {
    vi.stubEnv("HTTP_PROXY", " ");
    const config = { endpoint: plainEndpoint, codec: binary.JSON_CODEC };
    expect(() => new HTTPClient(config)).toThrow(
      'HTTP_PROXY is not a valid proxy URL: " "',
    );
    expect(() => trustCA(ca)).toThrow("HTTP_PROXY is not a valid proxy URL");
  });

  it.each(["proxy.example.com:3128", "localhost:3128"])(
    "should name a proxy variable with no scheme: %s",
    (value) => {
      vi.stubEnv("HTTP_PROXY", value);
      const config = { endpoint: plainEndpoint, codec: binary.JSON_CODEC };
      expect(() => new HTTPClient(config)).toThrow(
        `HTTP_PROXY is not a valid proxy URL: "${value}"`,
      );
    },
  );

  it("should use a lowercase proxy variable over an uppercase one", async () => {
    vi.stubEnv("HTTP_PROXY", " ");
    vi.stubEnv("http_proxy", proxyURL);
    await sendAndStream(false);
    const port = plainEndpoint.port.toString();
    expect(tunnels).toEqual([port, port]);
  });

  it("should name an invalid lowercase proxy variable", () => {
    vi.stubEnv("http_proxy", " ");
    const config = { endpoint: plainEndpoint, codec: binary.JSON_CODEC };
    expect(() => new HTTPClient(config)).toThrow(
      'http_proxy is not a valid proxy URL: " "',
    );
  });

  it("should connect directly when the lowercase proxy variable is empty", async () => {
    vi.stubEnv("http_proxy", "");
    await sendAndStream(false);
    expect(tunnels).toEqual([]);
  });

  it.each(["Bun", "Deno"])(
    "should leave the proxy to the runtime in %s",
    async (name) => {
      vi.stubGlobal(name, {});
      await sendAndStream(false);
      expect(tunnels).toEqual([]);
    },
  );

  it("should connect directly to a host in NO_PROXY", async () => {
    vi.stubEnv("NO_PROXY", "127.0.0.1");
    await sendAndStream(true, ca);
    expect(tunnels).toEqual([]);
  });

  it("should not read an untrusted proxy certificate as a target with TLS", async () => {
    vi.stubEnv("HTTP_PROXY", tlsProxyURL);
    const err = await new HTTPClient({
      endpoint: plainEndpoint,
      codec: binary.JSON_CODEC,
    })
      .send("/", { message: "hi" }, messageZ, messageZ)
      .catch((e: unknown) => e);
    expect(UntrustedCertificate.matches(err)).toBe(true);
    expect(RequiresTLS.matches(err)).toBe(false);
  });

  describe("with the CA of an HTTPS proxy in the system certificate store", () => {
    beforeAll(() => {
      const nodeTLS = process.getBuiltinModule("node:tls");
      const getCACertificates: typeof nodeTLS.getCACertificates = (type) =>
        type === "system" ? [ca] : nodeTLS.getCACertificates(type);
      const getBuiltinModule = process.getBuiltinModule.bind(process);
      vi.spyOn(process, "getBuiltinModule").mockImplementation((id: string) =>
        id === "node:tls" ? { ...nodeTLS, getCACertificates } : getBuiltinModule(id),
      );
    });

    afterAll(() => {
      vi.restoreAllMocks();
    });

    it("should send requests and streams through the proxy", async () => {
      vi.stubEnv("HTTP_PROXY", tlsProxyURL);
      await sendAndStream(false);
      const port = plainEndpoint.port.toString();
      expect(tunnels).toEqual([port, port]);
    });

    it("should trust the system store for the proxy with a caCert", async () => {
      vi.stubEnv("HTTP_PROXY", tlsProxyURL);
      await sendAndStream(false, createCA(dir, "other"));
      const port = plainEndpoint.port.toString();
      expect(tunnels).toEqual([port, port]);
    });
  });
});

describe("viaTLSProxy", () => {
  const recorder = (): { connector: Connector; targets: string[] } => {
    const targets: string[] = [];
    const connector: Connector = {
      fetch: async (target) => {
        targets.push(target);
        return await Promise.reject(new TypeError("Failed to fetch"));
      },
      dial: async (target) => {
        targets.push(target);
        return await Promise.reject(new Error("closed"));
      },
    };
    return { connector, targets };
  };
  const PROXY = "http://127.0.0.1:5000/secret";

  it("should send a request to the target's host and port under the proxy", async () => {
    const { connector, targets } = recorder();
    const proxied = viaTLSProxy(PROXY, connector);
    const init = { method: "POST", body: new Uint8Array(), headers: {} };
    await expect(
      proxied.fetch("https://core.lan:9090/api/v1/x?a=1", init),
    ).rejects.toThrow("Failed to fetch");
    expect(targets).toEqual([
      "http://127.0.0.1:5000/secret/core.lan/9090/api/v1/x?a=1",
    ]);
  });

  it("should dial a stream through the WebSocket form of the proxy", async () => {
    const { connector, targets } = recorder();
    await expect(
      viaTLSProxy(`${PROXY}/`, connector).dial("wss://[::1]/api/v1/stream", {}),
    ).rejects.toThrow("closed");
    expect(targets).toEqual([
      "ws://127.0.0.1:5000/secret/%5B%3A%3A1%5D/443/api/v1/stream",
    ]);
  });

  it("should send through an https proxy as wss", async () => {
    const { connector, targets } = recorder();
    const proxied = viaTLSProxy("https://proxy.lan/p", connector);
    await expect(proxied.dial("wss://core:9090/s", {})).rejects.toThrow("closed");
    expect(targets).toEqual(["wss://proxy.lan/p/core/9090/s"]);
  });

  it("should reject a proxy that is not an http or https URL", () => {
    expect(() => viaTLSProxy("127.0.0.1:5000")).toThrow("not a valid TLS proxy URL");
    expect(() => viaTLSProxy("ftp://127.0.0.1")).toThrow("not a valid TLS proxy URL");
  });

  it("should give the same Unreachable as a direct request when the proxy closes", async () => {
    const server = createHTTPServer((req) => req.socket.destroy());
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    onTestFinished(() => {
      server.close();
    });
    const { port } = server.address() as AddressInfo;
    const client = new HTTPClient({
      endpoint: new url.URL({ host: "core.lan", port: 9090 }),
      codec: binary.JSON_CODEC,
      secure: true,
      connector: viaTLSProxy(`http://127.0.0.1:${port}/secret`),
    });
    const err = await client
      .send("/x", { message: "a" }, messageZ, messageZ)
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(Unreachable);
    expect((err as Unreachable).url.host).toEqual("core.lan");
  });
});

describe("proxied", () => {
  const PROXY = "http://proxy.lan:3128";

  beforeEach(() => {
    for (const name of ["http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY"])
      vi.stubEnv(name, undefined);
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  const deno = (env: Record<string, string>) => ({
    createHttpClient: () => ({}),
    env: { get: (name: string) => env[name] },
  });

  it.each(["HTTP_PROXY", "https_proxy"])(
    "should be true in Bun when %s names a proxy",
    (name) => {
      vi.stubGlobal("Bun", {});
      vi.stubEnv(name, PROXY);
      expect(defaultConnector().proxied).toBe(true);
      expect(trustCA("ca").proxied).toBe(true);
    },
  );

  it("should be false in Bun without a proxy", () => {
    vi.stubGlobal("Bun", {});
    expect(defaultConnector().proxied).toBe(false);
    expect(trustCA("ca").proxied).toBe(false);
  });

  it("should be true in Deno when a proxy variable names a proxy", () => {
    vi.stubGlobal("Deno", deno({ HTTPS_PROXY: PROXY }));
    expect(defaultConnector().proxied).toBe(true);
    expect(trustCA("ca").proxied).toBe(true);
  });

  it("should be false in Deno without a proxy", () => {
    vi.stubGlobal("Deno", deno({}));
    expect(defaultConnector().proxied).toBe(false);
    expect(trustCA("ca").proxied).toBe(false);
  });

  it("should be true in Deno without the env permission", () => {
    vi.stubGlobal("Deno", {
      env: {
        get: () => {
          throw new Error("NotCapable");
        },
      },
    });
    expect(defaultConnector().proxied).toBe(true);
  });

  it("should be false in a browser, which does not read proxy variables", () => {
    vi.stubGlobal("document", {});
    vi.stubEnv("HTTP_PROXY", PROXY);
    expect(defaultConnector().proxied).toBe(false);
  });
});
