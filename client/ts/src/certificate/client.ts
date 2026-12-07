// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, filter, narrow } from "@synnaxlabs/x";
import { z } from "zod";

import { actions } from "@/actions";
import { createOf, reduceAll } from "@/certificate/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  replacePem,
  scopedActionZ,
  set,
} from "@/certificate/actions.gen";
import {
  type Certificate,
  certificateZ,
  fileCertificateZ,
  type Key,
  keyZ,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  storedCertificateZ,
} from "@/certificate/types.gen";
import { LINES } from "@/certificate/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/certificate/where.gen";
import { query } from "@/query";
import type { resource } from "@/resource";

export const ACTION_CHANNEL_NAME = "sy_certificate_action_set";
export const DELETE_CHANNEL_NAME = "sy_certificate_delete";

const newStoredZ = storedCertificateZ
  .omit({
    details: true,
    privateKey: true,
    uses: true,
  })
  .extend({
    /**
     * privateKeyPem is the private key as PEM. The Core checks that it matches the
     * certificate and saves it as a secret.
     */
    privateKeyPem: z.string().optional(),
  });

const newFileZ = fileCertificateZ.omit({ uses: true });

/**
 * A certificate to create. The Core reads the details of a stored certificate from its
 * PEM.
 */
export const newZ = z.discriminatedUnion("source", [newStoredZ, newFileZ]);
export type New = z.input<typeof newZ>;

const createReqZ = z.object({ certificates: newZ.array() });
const createResZ = z.object({ certificates: certificateZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const retrieveMultiParamsZ = filter.requestInputZ(
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
);

export type RetrieveSingleParams = {
  key: Key;
  /**
   * Fills `uses` with the resources that use the certificate and that the caller can
   * read. The retrieve then reads the Core, and the cache never holds the uses.
   */
  includeUses?: boolean;
};
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Certificate
> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Certificate>;
  /** The uses of the last retrieve that asked for them, keyed by certificate. */
  private readonly uses: Map<Key, resource.ID[] | undefined>;
  private readonly dispatcher: actions.Controller<Key, Certificate, Action>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, Certificate>({
      name: "certificates",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const uses = new Map<Key, resource.ID[] | undefined>();
    store.subscribe((event) => {
      if (event.variant === "delete") uses.delete(event.key);
    });
    // Every write to a certificate reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Certificate, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      onError: cache.onError,
      onEpoch: (callback) => cache.onEpoch(callback),
      onStreamDown: (callback) => cache.onStreamDown(callback),
      applied: async () => await cache.applied(),
      send: actions.sender(
        cfg.unary,
        "/certificate/dispatch",
        dispatchReqZ,
        dispatchResZ,
      ),
      reduce: reduceAll,
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "certificate",
      table: store,
      shortcut: shortcutZ,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.fetchThrough(req),
        // A matching certificate whose uses the client does not hold fetches the query
        // again.
        matches: (certificate, req) => {
          if (!matches(LINES, certificate, req.where)) return false;
          return req.includeUses === true && !uses.has(certificate.key) ? null : true;
        },
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
      compose: (certificate, q) =>
        narrow.isObject(q) && q.includeUses === true
          ? { ...certificate, uses: uses.get(certificate.key) }
          : certificate,
    });
    this.cfg = cfg;
    this.store = store;
    this.uses = uses;
    this.dispatcher = dispatcher;
  }

  /**
   * Creates certificates.
   * @throws {PathError} if a certificate has no name, a PEM does not parse, or a
   * private key does not match its certificate.
   * @throws {ValidationError} if a certificate with one of the keys exists.
   * @throws {AccessDeniedError} if the caller may not create certificates, or create
   * secrets for private keys.
   */
  async create(certificate: New): Promise<Certificate>;
  async create(certificates: New[]): Promise<Certificate[]>;
  async create(certificates: New | New[]): Promise<Certificate | Certificate[]> {
    const isMany = Array.isArray(certificates);
    const res = await this.cfg.unary.send(
      "/certificate/create",
      { certificates: array.toArray(certificates) },
      createReqZ,
      createResZ,
    );
    this.store.set(res.certificates);
    return isMany ? res.certificates : res.certificates[0];
  }

  /**
   * Renames a certificate.
   * @throws {PathError} if the name is empty.
   * @throws {NotFoundError} if no certificate has the key.
   * @throws {AccessDeniedError} if the caller may not update the certificate, or the
   * secret of its private key, which takes the new name.
   */
  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }

  /**
   * Replaces the PEM of a stored certificate. The Core broadcasts the new PEM and the
   * details of its leaf.
   * @throws {ValidationError} if the PEM is invalid, the certificate is a file
   * certificate, or the new leaf does not match the saved private key.
   * @throws {NotFoundError} if no certificate has the key.
   * @throws {AccessDeniedError} if the caller may not update the certificate.
   */
  async replacePem(key: Key, pem: string): Promise<void> {
    await this.dispatch(key, replacePem({ pem }));
  }

  /**
   * Applies the actions to the cached certificate until the Core echoes them, and sends
   * them to the Core to apply in one transaction. Path actions edit only the name, and
   * a new name also renames the secret of the private key.
   * @throws {Error} if the cached certificate cannot hold an action, before any send.
   * @throws {ValidationError} if the certificate cannot hold an action.
   * @throws {NotFoundError} if the certificate does not exist.
   * @throws {AccessDeniedError} if the caller may not update the certificate, or the
   * secret of its private key.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  /**
   * Deletes certificates and the secrets that hold their private keys.
   * @throws {AccessDeniedError} if the caller may not delete a certificate or the
   * secret of its private key.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keysArr = array.toArray(keys);
    const drop = () => [this.store.delete(keysArr)];
    await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/certificate/delete",
          { keys: keysArr },
          deleteReqZ,
          emptyResZ,
        ),
    });
    drop();
  }

  private async fetchThrough(req: RetrieveRequest): Promise<query.Answer<Certificate>> {
    const answer = await this.execRetrieve(req);
    if (req.includeUses !== true) return answer;
    return {
      records: answer.records.map(({ uses, ...certificate }) => {
        this.uses.set(certificate.key, uses);
        return certificate;
      }),
      seq: answer.seq,
    };
  }

  private async execRetrieve(req: RetrieveRequest): Promise<query.Answer<Certificate>> {
    const res = await this.cfg.unary.send(
      "/certificate/retrieve",
      req,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.certificates, seq: res.seq };
  }
}
