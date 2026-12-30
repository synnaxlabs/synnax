// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type access, auth, type avatar, user } from "@synnaxlabs/client";
import { binary, deep, errors, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

export type UseDeleteParams = user.Key | user.Key[];

const RESOURCE_NAME = "user";
const PLURAL_RESOURCE_NAME = "users";

export const { useUpdate: useDelete } = Flux.createUpdate<UseDeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.users.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export type RetrieveQuery = {
  key: user.Key;
};

export interface RenameParams extends Pick<user.User, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.users.rename(key, name);
    return data;
  },
});

export interface SetRoleParams {
  key: user.Key;
  role: access.role.Key;
}

export const { useUpdate: useSetRole } = Flux.createUpdate<SetRoleParams>({
  name: "user role",
  verbs: { present: "change", past: "changed", participle: "changing" },
  update: async ({ client, data }) => {
    await client.users.setRole(data.key, data.role);
    return data;
  },
});

export interface SetDisabledParams extends Pick<user.User, "key" | "disabled"> {}

/** Disables or enables a user. The Core ends the sessions of a user it disables. */
export const { useUpdate: useSetDisabled } = Flux.createUpdate<SetDisabledParams>({
  name: "user access",
  verbs: { present: "change", past: "changed", participle: "changing" },
  update: async ({ client, data }) => {
    await client.users.setDisabled(data.key, data.disabled);
    return data;
  },
});

const AVATAR_RESOURCE_NAME = "picture";

export interface SetAvatarParams {
  key: user.Key;
  /** The bytes of a JPEG, PNG, GIF, or WebP file. */
  image: Uint8Array<ArrayBuffer>;
}

export const { useUpdate: useSetAvatar } = Flux.createUpdate<SetAvatarParams>({
  name: AVATAR_RESOURCE_NAME,
  verbs: { present: "upload", past: "uploaded", participle: "uploading" },
  update: async ({ client, data }) => {
    await client.avatars.set(data.image, { user: data.key });
    return data;
  },
});

export const { useUpdate: useRemoveAvatar } = Flux.createUpdate<user.Key>({
  name: AVATAR_RESOURCE_NAME,
  verbs: { present: "remove", past: "removed", participle: "removing" },
  update: async ({ client, data }) => {
    await client.avatars.remove({ user: data });
    return data;
  },
});

export const { useUpdate: useResetAvatar } = Flux.createUpdate<user.Key>({
  name: AVATAR_RESOURCE_NAME,
  verbs: { present: "reset", past: "reset", participle: "resetting" },
  update: async ({ client, data }) => {
    await client.avatars.reset({ user: data });
    return data;
  },
});

const avatarQueries = Flux.createRetrieve<RetrieveQuery, avatar.Avatar[]>({
  name: AVATAR_RESOURCE_NAME,
  retrieve: async ({ client, query: { key } }) =>
    await client.avatars.retrieve({ users: [key] }),
  onChange: ({ client, query: { key } }, handler) =>
    client.avatars.watch({ users: [key] }).onChange(handler),
  getCached: ({ client, query: { key } }) =>
    client.avatars.watch({ users: [key] }).getCached(),
});

/**
 * The picture of a user as a URL for an img element, or null for a user with none. The
 * Core stores every picture as a JPEG.
 */
export const useAvatarImage = avatarQueries.createResultSelector(([a]) =>
  a == null || a.source === "removed"
    ? null
    : `data:image/jpeg;base64,${binary.encodeBase64(a.image)}`,
);

/**
 * Where the picture of a user comes from: `removed` for a user who chose to have none,
 * and null for a user with no picture and no such choice.
 */
export const useAvatarSource = avatarQueries.createResultSelector(
  ([a]) => a?.source ?? null,
);

const passwordZ = auth.password.plaintextZ.shape.password;
const usernameZ = auth.password.setUsernamePayloadZ.shape.username;

export const formSchema = user.userZ
  .pick({ role: true })
  .extend({
    key: user.keyZ.optional(),
    username: z.string(),
    password: z.string(),
    name: z.string().min(1, "Name is required"),
  })
  .superRefine(({ username, password }, ctx) => {
    if (username !== "" && password === "")
      ctx.addIssue({
        code: "custom",
        path: ["password"],
        message: "Password is required",
      });
    if (password !== "")
      passwordZ
        .safeParse(password)
        .error?.issues.forEach(({ message }) =>
          ctx.addIssue({ code: "custom", path: ["password"], message }),
        );
    if (username !== "")
      usernameZ
        .safeParse(username)
        .error?.issues.forEach(({ message }) =>
          ctx.addIssue({ code: "custom", path: ["username"], message }),
        );
    if (password !== "" && username === "")
      ctx.addIssue({
        code: "custom",
        path: ["username"],
        message: "Username is required",
      });
  });

export const formPath = deep.path<z.infer<typeof formSchema>>();

export type FormQuery = {
  key: user.Key;
};

const ZERO_FORM_VALUES: z.infer<typeof formSchema> = {
  username: "",
  name: "",
  password: "",
  role: "",
};

export const useForm = Flux.createForm<FormQuery, typeof formSchema>({
  name: "user",
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  update: async ({ client, value, set }) => {
    const { username, password, name, role } = value();
    const created = await client.users.create({ name, role });
    if (password !== "")
      try {
        await client.auth.passwords.create({
          subject: user.resourceID(created.key),
          username,
          password,
        });
      } catch (e) {
        // the caller asked for a login, so a user without it is removed
        await client.users.delete(created.key).catch(console.error);
        throw errors.fromUnknown(e);
      }
    set(formPath.key, created.key);
  },
});

export const { use, useResult, createResultSelector } = Flux.createRetrieve<
  Partial<RetrieveQuery>,
  user.User
>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query: { key } }) =>
    key == null
      ? await client.users.current.retrieve()
      : await client.users.retrieve(key),
  onChange: ({ client, query: { key } }, handler) =>
    key == null
      ? client.users.current.watch().onChange(handler)
      : client.users.watch(key).onChange(handler),
  getCached: ({ client, query: { key } }) =>
    key == null
      ? client.users.current.watch().getCached()
      : client.users.watch(key).getCached(),
});

export type RetrieveMultipleQuery = {
  keys: user.Key[];
};

/** Retrieves users by key, and leaves out the ones that do not exist. */
export const { useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  user.User[]
>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client, query: { keys } }) =>
    client.users.watch({ where: { key: { in: keys } } }),
  ),
});

export const useResultKey = createResultSelector(({ key }) => key);

export const useResultName = createResultSelector(({ name }) => name);
