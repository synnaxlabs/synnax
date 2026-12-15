// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type * as monacoT from "@codingame/monaco-vscode-editor-api";
import { type resource, status, type Synnax } from "@synnaxlabs/client";
import { EOF } from "@synnaxlabs/freighter";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { breaker, errors, TimeSpan } from "@synnaxlabs/x";
import { useEffect } from "react";
import type { Message, MessageReader, MessageWriter } from "vscode-jsonrpc";
import type {
  BaseLanguageClient,
  LanguageClientOptions,
  MessageTransports,
  Middleware,
} from "vscode-languageclient/browser";

import { parseResource } from "@/code/uri";

type Monaco = Pick<typeof monacoT, "editor" | "Uri">;

/** LSPMessage is a single framed LSP message carried over the transport. */
export interface LSPMessage {
  content: string;
}

/** LSPStream is the bidirectional message stream a language server is reached through.
 * It is structurally a Freighter stream of LSPMessages, so a concrete
 * `Stream<lspMessageZ, lspMessageZ>` satisfies it without code depending on the schema.
 */
export interface LSPStream {
  receive: () => Promise<LSPMessage>;
  send: (req: LSPMessage) => Promise<void>;
  closeSend: () => void;
}

const NOOP_DISPOSER = () => ({ dispose: () => {} });

interface FreighterTransportProps {
  stream: LSPStream;
}

const createFreighterTransport = ({
  stream,
}: FreighterTransportProps): {
  reader: MessageReader;
  writer: MessageWriter;
  closed: Promise<void>;
} => {
  let isClosed = false;
  let onCloseCallback: (() => void) | null = null;
  let onErrorCallback: ((error: Error) => void) | null = null;
  let onMessageCallback: ((message: Message) => void) | null = null;

  const { promise: closed, resolve: resolveClosed } = Promise.withResolvers<void>();

  const receiveLoop = async () => {
    try {
      while (!isClosed) {
        let msg: LSPMessage;
        try {
          msg = await stream.receive();
        } catch (err) {
          if (!EOF.matches(err)) onErrorCallback?.(errors.fromUnknown(err));
          break;
        }
        try {
          const parsed = JSON.parse(msg.content);
          onMessageCallback?.(parsed);
        } catch (parseError) {
          onErrorCallback?.(errors.fromUnknown(parseError));
        }
      }
    } finally {
      isClosed = true;
      onCloseCallback?.();
      resolveClosed();
    }
  };

  const reader: MessageReader = {
    listen: (callback) => {
      onMessageCallback = callback;
      receiveLoop().catch((err: unknown) => onErrorCallback?.(errors.fromUnknown(err)));
      return { dispose: () => (onMessageCallback = null) };
    },
    dispose: () => (isClosed = true),
    onError: (callback) => {
      onErrorCallback = callback;
      return { dispose: () => (onErrorCallback = null) };
    },
    onClose: (callback) => {
      onCloseCallback = callback;
      return { dispose: () => (onCloseCallback = null) };
    },
    onPartialMessage: NOOP_DISPOSER,
  };

  const writer: MessageWriter = {
    write: async (message) => {
      if (isClosed) throw new Error("Stream is closed");
      await stream.send({ content: JSON.stringify(message) });
    },
    dispose: () => (isClosed = true),
    onError: (callback) => {
      onErrorCallback = (err: Error) => callback([err, undefined, undefined]);
      return { dispose: () => (onErrorCallback = null) };
    },
    onClose: (callback) => {
      onCloseCallback = callback;
      return { dispose: () => (onCloseCallback = null) };
    },
    end: () => {
      isClosed = true;
      stream.closeSend();
    },
  };

  return { reader, writer, closed };
};

type LanguageClientConstructor = new (
  name: string,
  clientOptions: LanguageClientOptions,
  transports: MessageTransports,
) => BaseLanguageClient;

let languageClientConstructor: LanguageClientConstructor | null = null;

// loadLanguageClientConstructor lazily imports vscode-languageclient and builds the
// subclass on first use. The import is deferred so that merely importing this module
// does not pull in the browser-only language client and its monaco dependencies.
const loadLanguageClientConstructor = async (): Promise<LanguageClientConstructor> => {
  if (languageClientConstructor != null) return languageClientConstructor;
  const { BaseLanguageClient } = await import("vscode-languageclient/browser");
  class LanguageClient extends BaseLanguageClient {
    private readonly transports: MessageTransports;

    constructor(
      name: string,
      clientOptions: LanguageClientOptions,
      transports: MessageTransports,
    ) {
      super(name.toLowerCase(), name, clientOptions);
      this.transports = transports;
    }

    protected createMessageTransports(): Promise<MessageTransports> {
      return Promise.resolve(this.transports);
    }
  }
  return (languageClientConstructor = LanguageClient);
};

export interface LSPClientHandle {
  client: BaseLanguageClient;
  closed: Promise<void>;
}

// Monaco links a name to its definition only once it reads the text at the target, and
// it reads only models. Targets keeps a model for each stored record that a definition
// names and no editor holds.
interface Targets {
  /** Makes the model of each URI hold the current text of its record. */
  load: (uris: string[]) => Promise<void>;
  dispose: () => void;
}

const createTargets = (
  monaco: Monaco,
  read: (id: resource.ID) => Promise<string | null>,
): Targets => {
  const models = new Map<string, monacoT.editor.ITextModel>();
  let disposed = false;
  const loadOne = async (raw: string): Promise<void> => {
    const uri = monaco.Uri.parse(raw);
    const id = parseResource(uri);
    // A model that is not in models belongs to an editor.
    const held = (): boolean => !models.has(raw) && monaco.editor.getModel(uri) != null;
    if (id == null || held()) return;
    const text = await read(id);
    if (text == null || disposed || held()) return;
    const model = models.get(raw);
    if (model == null)
      // The language client sends each model of its language to the server.
      models.set(raw, monaco.editor.createModel(text, "plaintext", uri));
    else if (model.getValue() !== text) model.setValue(text);
  };
  return {
    load: async (uris) => {
      try {
        await Promise.all(uris.map(loadOne));
      } catch (e) {
        console.error("failed to read the target of a definition", e);
      }
    },
    dispose: () => {
      disposed = true;
      models.forEach((model) => model.dispose());
      models.clear();
    },
  };
};

const startLSPClient = async (
  stream: LSPStream,
  languageID: string,
  targets: Targets,
): Promise<LSPClientHandle> => {
  const { reader, writer, closed } = createFreighterTransport({ stream });
  const [LanguageClient, { CloseAction, ErrorAction }] = await Promise.all([
    loadLanguageClientConstructor(),
    import("vscode-languageclient/browser"),
  ]);
  const middleware: Middleware = {
    provideDefinition: async (document, position, token, next) => {
      const result = await next(document, position, token);
      const answers = result == null ? [] : Array.isArray(result) ? result : [result];
      await targets.load(
        answers.map((a) => ("targetUri" in a ? a.targetUri : a.uri).toString()),
      );
      return result;
    },
  };
  const client = new LanguageClient(
    "Language Server",
    {
      documentSelector: [languageID],
      middleware,
      errorHandler: {
        error: () => ({ action: ErrorAction.Continue }),
        closed: () => ({ action: CloseAction.DoNotRestart }),
      },
    },
    { reader, writer },
  );
  await client.start();
  return { client, closed };
};

const stopLSPClient = async (client: BaseLanguageClient): Promise<void> => {
  try {
    await client.stop();
  } catch {
    // Client may already be stopped if the stream died.
  }
};

const LSP_BREAKER_CONFIG: breaker.Config = {
  baseInterval: TimeSpan.seconds(1),
  maxRetries: 50,
  scale: 1.5,
};

const CONNECTING_STATUS = (): status.Status =>
  status.create({ variant: "loading", message: "Connecting to language server" });
const CONNECTED_STATUS = (): status.Status =>
  status.create({ variant: "success", message: "Language server connected" });
const INACTIVE_STATUS = (): status.Status =>
  status.create({ variant: "disabled", message: "Language server inactive" });

export interface UseLanguageServerParams {
  /** monaco gates connection: the server only starts once monaco has initialized. */
  monaco: Monaco | null;
  /** client is the cluster connection the server stream is opened against. */
  client: Synnax | null;
  /** languageID is the document selector the client subscribes to. */
  languageID: string;
  /** open opens the LSP message stream against the cluster. */
  open: (client: Synnax) => Promise<LSPStream>;
  /**
   * readResource returns the text of a stored record, or null when it has none. With
   * it, an editor links a name to its definition in a record that no editor holds.
   */
  readResource?: (client: Synnax, id: resource.ID) => Promise<string | null>;
  /** onStatus reports connection state transitions as status.Status values. */
  onStatus: (status: status.Status) => void;
}

/** useLanguageServer runs a reconnecting language client for the lifetime of the
 * calling component, opening the stream via open and reporting connection state through
 * onStatus. It is a no-op (and reports a disabled status) until both monaco and client
 * are ready. Connection failures never throw into render — they surface only through
 * onStatus. */
export const useLanguageServer = ({
  monaco,
  client,
  languageID,
  open,
  readResource,
  onStatus,
}: UseLanguageServerParams): void => {
  const onStatusRef = useSyncedRef(onStatus);
  const readResourceRef = useSyncedRef(readResource);
  useEffect(() => {
    if (monaco == null || client == null) {
      onStatusRef.current(INACTIVE_STATUS());
      return;
    }
    const abortController = new AbortController();
    const { signal } = abortController;
    const abortPromise = new Promise<void>((resolve) => {
      signal.onabort = () => resolve();
    });
    let currentHandle: LSPClientHandle | null = null;
    let currentStream: LSPStream | null = null;
    const targets = createTargets(monaco, async (id) => {
      const read = readResourceRef.current;
      return read == null ? null : await read(client, id);
    });
    const run = async () => {
      const b = new breaker.Breaker(LSP_BREAKER_CONFIG);
      while (!signal.aborted) {
        onStatusRef.current(CONNECTING_STATUS());
        try {
          const stream = await open(client);
          if (signal.aborted) {
            stream.closeSend();
            return;
          }
          currentStream = stream;
          const handle = await startLSPClient(stream, languageID, targets);
          if (signal.aborted) {
            await stopLSPClient(handle.client);
            stream.closeSend();
            return;
          }
          currentHandle = handle;
          b.reset();
          onStatusRef.current(CONNECTED_STATUS());
          await Promise.race([handle.closed, abortPromise]);
          currentHandle = null;
          currentStream = null;
          if (signal.aborted) return;
        } catch (e) {
          onStatusRef.current(
            status.fromException(e, "Failed to connect to the language server"),
          );
          currentHandle = null;
          currentStream = null;
        }
        if (!(await b.wait())) {
          onStatusRef.current(
            status.create({
              variant: "error",
              message: "Failed to reach the language server",
              description:
                "The language server did not answer after repeated attempts.",
            }),
          );
          return;
        }
      }
    };
    run().catch((err: unknown) => {
      console.error("language server connection loop threw", err);
    });
    return () => {
      abortController.abort();
      if (currentHandle != null)
        stopLSPClient(currentHandle.client).catch((err: unknown) => {
          console.error("failed to stop language server client", err);
        });
      currentStream?.closeSend();
      targets.dispose();
      onStatusRef.current(INACTIVE_STATUS());
    };
  }, [client, monaco, languageID, open]);
};
