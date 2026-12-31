// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type access,
  AccessDeniedError,
  actions,
  DisconnectedError,
  link,
  NotFoundError,
  PathError,
  query,
  type Synnax,
  type tls,
  user,
} from "@synnaxlabs/client";
import { deep, errors, type net, sync, TimeSpan } from "@synnaxlabs/x";

/** The role that the user of this Core gets on the other Core, which it can update. */
export const ROLE_THERE = "Managing Core";

/** The role that the user of the other Core has here, where it only views data. */
export const ROLE_HERE = "Viewer";

/** Raised when the name of a link does not fit, as when another link here has it. */
export class NameError extends errors.createTyped("console.core_link.name") {}

/**
 * How long this Core has to say whether a new link connects. It gives up on the other
 * Core after 10 seconds, so a longer silence is its own.
 */
const ANSWER_LIMIT = TimeSpan.seconds(20);

/** A failed step of a pairing takes back the steps before it, the last one first. */
class Undo {
  private readonly steps: { made: string; remove: () => Promise<unknown> }[] = [];

  add(made: string, remove: () => Promise<unknown>): void {
    this.steps.push({ made, remove });
  }

  /**
   * @returns what stays, because it could not be removed or its Core does not answer.
   */
  async apply(): Promise<string[]> {
    const left = this.steps.toReversed();
    const removeAll = async (): Promise<void> => {
      for (const step of [...left])
        try {
          await step.remove();
          left.splice(left.indexOf(step), 1);
        } catch (e) {
          console.error(`failed to remove ${step.made}`, e);
        }
    };
    try {
      await sync.withTimeout(
        removeAll(),
        ANSWER_LIMIT,
        () => new Error(`no answer within ${ANSWER_LIMIT.toString()}`),
      );
    } catch (e) {
      console.error("failed to remove all that a link made", e);
    }
    return left.map(({ made }) => made);
  }
}

const describeLeft = (left: string[]): string =>
  `Delete what is left: ${left.join(", ")}.`;

const allOrNothing = async <T>(
  make: (undo: Undo) => Promise<T>,
  describe = describeLeft,
): Promise<T> => {
  const undo = new Undo();
  try {
    return await make(undo);
  } catch (e) {
    const left = await undo.apply();
    if (left.length === 0) throw errors.fromUnknown(e);
    const reason = errors.fromUnknown(e).message;
    throw new Error(`${reason} ${describe(left)}`, { cause: e });
  }
};

/**
 * Returns the name of the Core of a client, or undefined when nobody named the Core.
 * @throws {Error} if the client cannot connect.
 */
export const retrieveName = async (client: Synnax): Promise<string | undefined> => {
  const { details } = await client.connect();
  return details.coreName === "" ? undefined : details.coreName;
};

/**
 * Names a Core that has no name, which a link needs. Nothing takes the name back,
 * because a Core that has one cannot go without.
 */
const ensureNamed = async (
  client: Synnax,
  name: string,
  called: string,
): Promise<void> => {
  if ((await retrieveName(client)) != null) return;
  try {
    await client.core.rename(name);
  } catch (e) {
    if (!AccessDeniedError.matches(e)) throw errors.fromUnknown(e);
    throw new Error(
      `${called} has no name. Ask a person who manages it to name it in Settings, then try again.`,
      { cause: e },
    );
  }
};

const retrieveRole = async (client: Synnax, name: string): Promise<access.role.Key> => {
  const roles = await client.access.roles.retrieve({ where: { name: { eq: name } } });
  if (roles.length === 0) throw new NotFoundError(`role ${name} not found`);
  return roles[0].key;
};

/** Says who can help when a person may not make users on the Core of the given name. */
const explainUserRefusal = (e: unknown, onName: string): Error =>
  AccessDeniedError.matches(e)
    ? new Error(
        `You may not make users on ${onName}. Ask an Owner of ${onName} to link the Cores, or use an API key.`,
        { cause: e },
      )
    : errors.fromUnknown(e);

const hasUser = async (on: Synnax, onName: string, name: string): Promise<boolean> => {
  try {
    return (await on.users.retrieve({})).some((u) => u.name === name);
  } catch (e) {
    throw explainUserRefusal(e, onName);
  }
};

/**
 * Checks that neither Core has a link or a user with a name that the pairing gives. One
 * that is there can belong to another Core, so nothing takes it over.
 * @throws {Error} with all that is in the way on both Cores.
 */
const ensureNamesFree = async ({
  here,
  there,
  hereName,
  name,
  viewable,
}: Pick<
  PairParams,
  "here" | "there" | "hereName" | "name" | "viewable"
>): Promise<void> => {
  const blockers: string[] = [];
  const taken: string[] = [];
  if (await hasUser(there, name, hereName)) taken.push("a user");
  if (viewable) {
    const links = await there.links.retrieve({ where: { name: { eq: hereName } } });
    // The Core keeps the user of a link, so the link goes first.
    if (links.length > 0) taken.unshift("a link");
  }
  if (taken.length > 0)
    blockers.push(
      `${name} already has ${taken.join(" and ")} named ${hereName}. Delete ${taken.length === 1 ? "it" : "them"} on ${name}, or give this Core another name.`,
    );
  if (viewable && (await hasUser(here, hereName, name)))
    blockers.push(
      `This Core already has a user named ${name}. Delete it, or give the link another name.`,
    );
  if (blockers.length > 0) throw new Error(blockers.join(" "));
};

interface LoginParams {
  /** The Core that gets the user. */
  on: Synnax;
  /** The name of that Core. */
  onName: string;
  /** The Core that stores the API key of the user. */
  storedOn: Synnax;
  /** The name of the Core that logs in, which the user gets. */
  name: string;
  role: string;
}

const createUser = async (
  on: Synnax,
  onName: string,
  { name, role }: { name: string; role: string },
): Promise<user.User> => {
  try {
    return await on.users.create({ name, role: await retrieveRole(on, role) });
  } catch (e) {
    throw explainUserRefusal(e, onName);
  }
};

/**
 * Makes a user for a Core on another one, and stores its API key as a secret on the
 * Core that logs in. The key goes from the one answer to the next call, and nowhere
 * else.
 */
const createLogin = async (
  { on, onName, storedOn, name, role }: LoginParams,
  undo: Undo,
): Promise<{ user: user.Key; secret: string }> => {
  const created = await createUser(on, onName, { name, role });
  // The API keys of a user go with the user.
  undo.add(`the user ${name} on ${onName}`, async () => {
    await on.users.delete(created.key);
  });
  const { token } = await on.auth.apiKeys.create({
    name: "Link",
    subject: user.resourceID(created.key),
  });
  const secret = await storedOn.secrets.create(
    { name: `${onName} API key`, source: "stored", value: token },
    { renameIfTaken: true },
  );
  undo.add(`the secret ${secret.name}`, async () => {
    await storedOn.secrets.delete(secret.key);
  });
  return { user: created.key, secret: secret.key };
};

/**
 * Waits for the result of the first try of a link on its route.
 * @param before - The status from before the route changed. This Core can still give it
 * first, so only a newer one counts, and it must be about the same Core.
 * @throws {Error} if another Core than before answers.
 * @throws {Error} with the text of the Core if the link does not connect.
 * @throws {Error} if this Core gives no result in time.
 */
const awaitConnected = async (
  client: Synnax,
  key: link.Key,
  before?: link.Status,
): Promise<void> => {
  const live = client.links.watch({ key, includeStatus: true });
  let stop: (() => void) | undefined;
  const tried = new Promise<link.Status>((resolve, reject) => {
    const check = (status?: link.Status) => {
      if (status == null || status.details.state === "connecting") return;
      if (before == null || status.time.after(before.time)) resolve(status);
    };
    stop = live.onChange((changed) => {
      if (query.isLive(changed)) check(changed.status);
    });
    live.retrieve().then(({ status }) => check(status), reject);
  });
  try {
    const status = await sync.withTimeout(
      tried,
      ANSWER_LIMIT,
      () => new Error("This Core did not answer. Check that it is on, then try again."),
    );
    const { details, message, description } = status;
    // Another Core refuses the API key, so its key comes before its answer.
    const known = before?.details.cluster;
    if (known != null && details.cluster != null && details.cluster !== known)
      throw new Error("This is another Core. Link it as a new one.");
    // A link to a Core of another minor release is up for an update of that Core.
    if (details.state === "connected" || details.state === "other_release") return;
    throw new Error(description === "" ? message : description);
  } finally {
    stop?.();
  }
};

export interface DialParams {
  /** This Core, which opens the link. */
  here: Synnax;
  /** The name of this Core. This Core takes it when it has none. */
  hereName: string;
  /** The name of the link. */
  name: string;
  address: net.Address;
  transport: tls.Transport;
  /** The secret here that holds an API key of the other Core. */
  secret: string;
}

const createDial = async (
  { here, name, address, transport, secret }: Omit<DialParams, "hereName">,
  caller: user.Key | undefined,
  undo: Undo,
): Promise<link.Link> => {
  let created: link.Link;
  try {
    created = await here.links.create({
      name,
      route: { type: "dial", address, transport, user: caller },
      secret,
    });
  } catch (e) {
    if (PathError.matchExact(e) && e.path.join(".") === "name")
      throw new NameError(e.error.message, { cause: e });
    throw errors.fromUnknown(e);
  }
  undo.add(`the link ${created.name}`, async () => {
    await here.links.delete(created.key);
  });
  await awaitConnected(here, created.key);
  return created;
};

/**
 * Links this Core to another one with an API key that a person made there. A link that
 * does not connect is deleted again.
 * @throws {NameError} if the name of the link does not fit.
 * @throws {Error} with the text of the Core if the link does not connect.
 */
export const dial = async ({ hereName, ...params }: DialParams): Promise<link.Link> => {
  await ensureNamed(params.here, hereName, "This Core");
  return await allOrNothing(async (undo) => await createDial(params, undefined, undo));
};

const createAnswer = async (
  there: Synnax,
  thereName: string,
  answer: link.New,
): Promise<link.Link> => {
  try {
    return await there.links.create(answer);
  } catch (e) {
    const { message } = errors.fromUnknown(e);
    throw new Error(`${thereName} refused its link: ${message}`, { cause: e });
  }
};

export interface PairParams extends Omit<DialParams, "secret"> {
  /** The other Core, with the login of a person who may make users there. */
  there: Synnax;
  /** Whether people on the other Core may view this Core. */
  viewable: boolean;
}

/**
 * Links this Core to another one, and makes the users, the API keys, and the secrets
 * that the link needs on both. When a step fails, it deletes all that it made. The
 * other Core takes the name of the link when it has no name and is to view this one.
 * @throws {NameError} if the name of the link does not fit.
 * @throws {Error} if a Core has a user or a link with a name that the link needs there.
 * @throws {Error} if a person may not name a Core that has no name, or make users on a
 * Core.
 * @throws {Error} with the text of the Core if the link does not connect.
 */
export const pair = async ({
  here,
  there,
  hereName,
  name,
  address,
  transport,
  viewable,
}: PairParams): Promise<link.Link> => {
  await ensureNamesFree({ here, there, hereName, name, viewable });
  if (viewable) await ensureNamed(there, name, name);
  await ensureNamed(here, hereName, "This Core");
  return await allOrNothing(async (undo) => {
    const login = await createLogin(
      { on: there, onName: name, storedOn: here, name: hereName, role: ROLE_THERE },
      undo,
    );
    let caller: user.Key | undefined;
    if (viewable) {
      const guest = await createLogin(
        { on: here, onName: hereName, storedOn: there, name, role: ROLE_HERE },
        undo,
      );
      // The other Core takes a call back only through a link that it holds already.
      const answer = await createAnswer(there, name, {
        name: hereName,
        route: { type: "answer", user: login.user },
        secret: guest.secret,
      });
      undo.add(`the link ${answer.name} on ${name}`, async () => {
        await there.links.delete(answer.key);
      });
      caller = guest.user;
    }
    return await createDial(
      { here, name, address, transport, secret: login.secret },
      caller,
      undo,
    );
  });
};

export interface RerouteParams extends Pick<DialParams, "address" | "transport"> {
  /** The client of this Core, or null while the Console has none. */
  here: Synnax | null;
  /** The key of a link that this Core opens. */
  key: link.Key;
}

/**
 * Leads a link to a new address of the same Core, and waits until it connects there.
 * The link keeps its user and its API key. When it does not connect, it gets its old
 * address back.
 * @throws {Error} if another Core answers at the address.
 * @throws {Error} with the text of the Core if the link does not connect.
 */
export const reroute = async ({
  here,
  key,
  address,
  transport,
}: RerouteParams): Promise<void> => {
  if (here == null) throw new DisconnectedError();
  const old = await here.links.retrieve({ key, includeStatus: true });
  if (old.route.type !== "dial")
    throw new Error(`${old.name} opens this link. Change the address there.`);
  const route: link.Route = { ...old.route, address, transport };
  if (deep.equal(route, old.route)) return;
  const replace = async (from: link.Route, to: link.Route): Promise<void> =>
    await here.links.dispatch(
      key,
      actions.diffFields(link.linkZ, { route: from }, { route: to }, ["route"]),
    );
  await allOrNothing(
    async (undo) => {
      await replace(old.route, route);
      undo.add("the new address", async () => await replace(route, old.route));
      await awaitConnected(here, key, old.status);
    },
    () => "The link keeps the new address.",
  );
};
