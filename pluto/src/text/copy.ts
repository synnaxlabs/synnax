// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type project, query, type Synnax, type text } from "@synnaxlabs/client";

/** The size and the weight of each text style that a copy uses, by the style's key. */
export type Looks = Record<text.Key, text.FixedRef>;

// The style as the client holds it, or as it was before its delete.
const lastOf = (client: Synnax, key: text.Key): text.Style | undefined => {
  const style = client.textStyles.watch(key).getCached();
  return query.Deleted.matches(style) ? style.corpse : style;
};

const fixed = ({ size, weight }: text.Style): text.FixedRef => ({
  type: "fixed",
  size,
  weight,
});

/** @returns the look of each text style that the value uses, for a copy to carry. */
export const looksIn = (client: Synnax, value: unknown): Looks => {
  const looks: Looks = {};
  query.mapNamed(value, (ref) => {
    const style = lastOf(client, ref.key);
    if (style != null) looks[ref.key] = fixed(style);
    return ref;
  });
  return looks;
};

/**
 * Returns what a pasted text stores for a named reference, or undefined when the key is
 * of no known text style, as for a named color.
 */
type PasteRef = (ref: query.NamedRef) => text.Ref | undefined;

/**
 * Returns the function that a paste maps the named references of the copied value with.
 * It keeps a reference, or gives the size and the weight of the style when the document
 * cannot use it, as after a delete, in another project, or on another Core. It first
 * asks the Core for each style that the client has not loaded, as in a new window.
 * @param project - The project of the document that takes the paste.
 * @param looks - What the copy carries. See {@link looksIn}.
 */
export const createPasteRef = async (
  client: Synnax,
  copied: unknown,
  project?: project.Key,
  looks: Looks = {},
): Promise<PasteRef> => {
  const missing = new Set<string>();
  query.mapNamed(copied, (ref) => {
    const isColor = client.colors.watch(ref.key).getCached() != null;
    if (!isColor && lastOf(client, ref.key) == null) missing.add(ref.key);
    return ref;
  });
  if (missing.size > 0)
    await client.textStyles.retrieve({ where: { key: { in: [...missing] } } });
  return (ref) => {
    const style = lastOf(client, ref.key);
    if (style == null) return looks[ref.key];
    const live = query.isLive(client.textStyles.watch(ref.key).getCached());
    const usable = live && (style.project == null || style.project === project);
    return usable ? ref : fixed(style);
  };
};
