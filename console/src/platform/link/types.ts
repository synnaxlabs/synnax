// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax } from "@synnaxlabs/client";

import { Session } from "@/session";

// A desktop link has the form synnax://cluster/<cluster-key> for a cluster or
// synnax://cluster/<cluster-key>/<resource-type>/<resource-key> for another resource.
// The cluster names the target rather than a Core record, so a link opens through
// whichever Core the person receiving it reaches the cluster with. A web link is the
// served Console's URL with the resource's type and key as query parameters. The page
// talks to the Core that serves it alone, so a web link names no cluster.

const PREFIX = `synnax://cluster/`;

const TYPE_PARAM = "type";
const KEY_PARAM = "key";
const CORE_PARAM = "core";

/** @returns the desktop link to the cluster, or to the resource in it. */
const createDesktop = (clusterKey: string, id?: resource.ID, core?: string): string => {
  if (id == null) return `${PREFIX}${clusterKey}`;
  const link = `${PREFIX}${clusterKey}/${id.type}/${id.key}`;
  return core == null ? link : `${link}?${CORE_PARAM}=${core}`;
};

/** @returns the link to the Console at base, or to the resource on it. */
const createWeb = (base: string, id?: resource.ID, core?: string): string => {
  const url = new URL(base);
  url.search = "";
  url.hash = "";
  if (id != null) {
    url.searchParams.set(TYPE_PARAM, id.type);
    url.searchParams.set(KEY_PARAM, id.key);
    if (core != null) url.searchParams.set(CORE_PARAM, core);
  }
  return url.toString();
};

/**
 * Returns the link to the cluster, or to the resource in it, for this runtime.
 * @param core - The cluster key of the linked Core that has the resource. The link
 * still opens through the cluster, which the person receiving it can reach.
 */
export const create = (clusterKey: string, id?: resource.ID, core?: string): string =>
  Session.Runtime.ENGINE === "tauri"
    ? createDesktop(clusterKey, id, core)
    : createWeb(window.location.href, id, core);

/** @returns url without the parameters of a web link. */
export const strip = (url: string): string => {
  const parsed = new URL(url);
  parsed.searchParams.delete(TYPE_PARAM);
  parsed.searchParams.delete(KEY_PARAM);
  parsed.searchParams.delete(CORE_PARAM);
  return parsed.toString();
};

export interface Target {
  /** The cluster a desktop link names. A web link opens on the page's Core. */
  clusterKey?: string;
  resource?: { type: string; key: string };
  /** The cluster key of the linked Core that has the resource, if not this one. */
  core?: string;
}

const isPresent = (part: string | null): part is string => part != null && part !== "";

const parseDesktop = (url: string): Target | null => {
  const [path, search] = url.slice(PREFIX.length).split("?");
  const [clusterKey, type, key, ...rest] = path.split("/");
  if (!isPresent(clusterKey) || rest.length > 0) return null;
  if (type == null && key == null) return { clusterKey };
  if (!isPresent(type) || !isPresent(key)) return null;
  const core = new URLSearchParams(search).get(CORE_PARAM);
  return { clusterKey, resource: { type, key }, ...(isPresent(core) && { core }) };
};

const parseWeb = (url: string): Target | null => {
  if (!URL.canParse(url)) return null;
  const { searchParams } = new URL(url);
  const type = searchParams.get(TYPE_PARAM);
  const key = searchParams.get(KEY_PARAM);
  if (!isPresent(type) || !isPresent(key)) return null;
  const core = searchParams.get(CORE_PARAM);
  return { resource: { type, key }, ...(isPresent(core) && { core }) };
};

/** @returns what a desktop or web link opens, or null when url is not a link. */
export const parse = (url: string): Target | null =>
  url.startsWith(PREFIX) ? parseDesktop(url) : parseWeb(url);

export interface Connect {
  (clusterKey: string): Promise<Synnax>;
}

export interface HandlerParams {
  client: Synnax;
  key: string;
}

export interface Handler {
  (params: HandlerParams): Promise<void>;
}

// UseHandler is a hook that returns a Handler for a single resource type.
export interface UseHandler {
  (): Handler;
}
