// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  breaker,
  type CrudeTimeSpan,
  errors,
  timer,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import type { apiKey } from "@/auth/apikey";
import type { Client, SaveAPIKey } from "@/auth/auth";
import { AuthError, BusyError, NotFoundError } from "@/errors";

const DEFAULT_RENEW_LEAD = 0.2;
const DOCS =
  "https://docs.synnaxlabs.com/reference/client/connect#typescript-save-api-key";

export interface APIKeyRenewerConfig {
  /**
   * Stores a new token. The client uses the token only after the save succeeds, and a
   * save that fails runs again. Without it, the renewer does not rotate the key, and
   * warns when it is due.
   */
  save?: SaveAPIKey;
  /**
   * The part of the key's lifetime that is left when it is due, greater than 0 and less
   * than 1. Defaults to 0.2.
   */
  renewLead?: number;
  /** The wait after the first failure, doubled each time. Defaults to 10 seconds. */
  retryBaseInterval?: CrudeTimeSpan;
  /** The longest wait between attempts. Defaults to 10 minutes. */
  retryMaxInterval?: CrudeTimeSpan;
  /**
   * Returns how far the clock of this host is ahead of the clock of the Core, which
   * sets the times of the key. Without it, the clocks count as equal.
   */
  clockSkew?: () => TimeSpan;
  /** Receives each failure, and the warning that a key expires. */
  onWarning: (message: string) => void;
}

/**
 * Rotates the API key of a client before the key expires, from start until stop. Does
 * nothing for a client that logged in another way.
 */
export class APIKeyRenewer {
  private readonly client: Client;
  private readonly save?: SaveAPIKey;
  private readonly renewLead: number;
  private readonly retryInterval: { baseInterval: TimeSpan; maxInterval: TimeSpan };
  private readonly clockSkew: () => TimeSpan;
  private readonly onWarning: (message: string) => void;
  private readonly stopping = new AbortController();
  private readonly stopped: Promise<void>;
  private running?: Promise<void>;

  constructor(
    client: Client,
    {
      save,
      renewLead = DEFAULT_RENEW_LEAD,
      retryBaseInterval = TimeSpan.seconds(10),
      retryMaxInterval = TimeSpan.minutes(10),
      clockSkew = () => TimeSpan.ZERO,
      onWarning,
    }: APIKeyRenewerConfig,
  ) {
    this.client = client;
    this.save = save;
    this.renewLead = renewLead;
    this.retryInterval = {
      baseInterval: new TimeSpan(retryBaseInterval),
      maxInterval: new TimeSpan(retryMaxInterval),
    };
    this.clockSkew = clockSkew;
    this.onWarning = onWarning;
    const { promise, resolve } = Promise.withResolvers<void>();
    this.stopped = promise;
    this.stopping.signal.addEventListener("abort", () => resolve(), { once: true });
  }

  /** Starts renewal once the client has logged in. Later calls do nothing. */
  start(): void {
    this.running ??= this.run();
  }

  /** Stops renewal, and waits for a request or save in flight. */
  async stop(): Promise<void> {
    this.stopping.abort();
    await this.running;
  }

  private async run(): Promise<void> {
    try {
      await this.renew();
    } catch (e) {
      if (this.stopping.signal.aborted) return;
      this.onWarning(
        "Stopped the renewal of the API key, because the Core refused the key: " +
          `${errors.fromUnknown(e).message}. The key expired, was deleted, or was ` +
          "rotated by another client.",
      );
    }
  }

  private async renew(): Promise<void> {
    let key = await this.retry("retrieve the API key", async () => await this.own());
    while (key != null && !key.expires.equals(TimeStamp.MAX))
      if (await this.waitUntilDue(key))
        // Another client can have rotated the key during the wait.
        key = await this.retry("retrieve the API key", async () => await this.own());
      else if (this.save == null) {
        // Synnax Desktop replaces its own key, so no save can keep the streams open.
        const help = this.client.apiKeyLoadable
          ? "Synnax Desktop makes a new key before then. To use it, create the " +
            "client again."
          : `To keep them open, see ${DOCS}`;
        this.onWarning(
          `The API key ${key.name} expires at ${key.expires.toString()}. The Core ` +
            `then ends the session of this client and closes its streams. ${help}`,
        );
        return;
      } else {
        const { save } = this;
        key = await this.retry(
          "rotate the API key",
          async () => await this.rotate(save),
        );
      }
  }

  /** Waits until the key is due. Resolves to whether it had to wait. */
  private async waitUntilDue({ rotated, expires }: apiKey.APIKey): Promise<boolean> {
    const due = expires.sub(rotated.span(expires).mult(this.renewLead));
    let waited = false;
    while (true) {
      const now = TimeStamp.now().sub(this.clockSkew());
      if (!now.before(due)) return waited;
      const left = now.span(due);
      // The skew can change during a long wait.
      await this.wait(left.lessThan(TimeSpan.MINUTE) ? left : TimeSpan.MINUTE);
      waited = true;
    }
  }

  /** Retrieves the key the client logs in with, or null when it no longer uses one. */
  private async own(): Promise<apiKey.APIKey | null> {
    const id = this.client.apiKeyID;
    if (id == null) return null;
    const key = (await this.client.apiKeys.retrieve()).find((k) => k.key === id);
    if (key == null)
      throw new NotFoundError("the API key of this client was not found");
    return key;
  }

  private async rotate(save: SaveAPIKey): Promise<apiKey.APIKey | null> {
    if (this.client.apiKeyID == null) return null;
    const { key } = await this.client.rotateAPIKey(
      async (token) =>
        // A save that sends a request of its own says nothing about this client's key.
        await this.retry("save the rotated API key", async () => await save(token), {
          retryAuth: true,
        }),
    );
    return key;
  }

  /**
   * Runs attempt until it succeeds, with a longer wait after each failure. Throws when
   * the renewer stops first.
   * @throws {AuthError} if attempt does, unless retryAuth is set. A busy Core has not
   * refused the key, so that attempt runs again.
   */
  private async retry<T>(
    action: string,
    attempt: () => Promise<T>,
    { retryAuth = false }: { retryAuth?: boolean } = {},
  ): Promise<T> {
    const brk = new breaker.Breaker({
      ...this.retryInterval,
      maxRetries: Infinity,
      scale: 2,
      sleepFn: async (span) => await this.wait(span),
    });
    while (true) {
      this.stopping.signal.throwIfAborted();
      try {
        return await attempt();
      } catch (e) {
        this.stopping.signal.throwIfAborted();
        const err = errors.fromUnknown(e);
        if (!retryAuth && AuthError.matches(err) && !BusyError.matches(err)) throw err;
        this.onWarning(`Failed to ${action}, trying again: ${err.message}`);
      }
      await brk.wait();
    }
  }

  /** Waits for the span. Throws when the renewer stops first. */
  private async wait(span: TimeSpan): Promise<void> {
    const { expired, cancel } = timer.start(span);
    await Promise.race([expired, this.stopped]);
    cancel();
    this.stopping.signal.throwIfAborted();
  }
}
