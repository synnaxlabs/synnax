// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, rack, resource, udp } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, net, primitive, uuid, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { Address } from "@/platform/address";

/**
 * The fields of the connect form of a socket. An empty local address binds every
 * interface, and local port 0 lets the operating system pick one.
 */
export const formSchema = z
  .object({
    key: udp.socket.keyZ.or(z.literal("")),
    rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
    name: resource.nameZ.min(1, "Name is required"),
    localAddress: z.string(),
    localPort: zod.uint16,
    remote: z.object({ host: z.string(), port: Address.portZ }).optional(),
    status: udp.socket.statusZ.optional(),
  })
  .superRefine(({ localAddress, localPort, remote }, ctx) => {
    const host = localAddress.trim();
    if (host !== "" && !net.ipZ.safeParse(host).success)
      ctx.addIssue({
        code: "custom",
        path: ["localAddress"],
        message: "Listen address must be an IP address",
      });
    if (remote != null) {
      const parsed = net.hostZ.safeParse(remote.host.trim());
      if (!parsed.success)
        ctx.addIssue({
          code: "custom",
          path: ["remote", "host"],
          message: parsed.error.issues[0].message,
        });
    }
    if (localPort === 0 && remote == null)
      ctx.addIssue({
        code: "custom",
        path: ["localPort"],
        message: Address.PORT_REQUIRED_MESSAGE,
      });
  });

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

export const INITIAL_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "",
  localAddress: "",
  localPort: 0,
};

const toForm = ({ key, rack, name, local, remote, status }: udp.socket.Socket) => ({
  key,
  rack,
  name,
  localAddress: local.host ?? "",
  localPort: local.port ?? 0,
  remote,
  status,
});

/** @returns the fields of the socket that the form describes. */
export const toSocket = ({
  rack,
  name,
  localAddress,
  localPort,
  remote,
}: FormValues) => {
  const host = localAddress.trim();
  return {
    rack,
    name,
    local: {
      host: host === "" ? undefined : host,
      port: localPort === 0 ? undefined : localPort,
    },
    remote: remote == null ? undefined : { ...remote, host: remote.host.trim() },
  };
};

const EDITABLE_FIELDS = ["rack", "name", "local", "remote"] as const;

/**
 * The connect form of a UDP socket. A save creates the socket when the Core has no
 * socket with the form's key, else sets each field that changed.
 */
export const useForm = Flux.createForm<
  udp.socket.RetrieveSingleParams,
  typeof formSchema
>({
  name: "UDP socket",
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ includeStatus: true, ...query }),
  retrieve: async ({ client, query }) =>
    toForm(await client.udp.sockets.retrieve(query)),
  update: async ({ client, value, set, stored }) => {
    const values = value();
    const next = toSocket(values);
    let key = values.key;
    let base: Partial<udp.socket.Socket> | undefined;
    if (stored == null)
      if (primitive.isZero(key)) {
        key = uuid.create();
        set(formPath.key, key);
      } else
        // An earlier create with this key may have committed before its reply was lost.
        [base] = await client.udp.sockets.retrieve({ where: { key: { eq: key } } });
    else base = toSocket(stored);
    if (base == null) {
      await client.udp.sockets.create({ ...next, key });
      return;
    }
    const edits = actions.diffFields(udp.socket.socketZ, base, next, [
      ...EDITABLE_FIELDS,
    ]);
    if (edits.length > 0) await client.udp.sockets.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, get, reset, set }) => [
    client.udp.sockets.onSet((changed) => {
      if (changed.key !== key) return;
      const status = get(formPath.status, { optional: true })?.value;
      reset({ ...toForm(changed), status });
    }),
    client.statuses.onSet((changed) => {
      const { owner } = changed;
      if (owner == null || !resource.idsEqual(owner, udp.socket.resourceID(key)))
        return;
      set(formPath.status, udp.socket.statusZ.parse(changed));
    }),
  ],
});
