// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * Adds the style block of an Astro component to a browser spec, which cannot render the
 * component itself. The rules lose their component scope.
 *
 * @param source - The source of the component, from a `?raw` import.
 */
export const AstroStyle = ({ source }: { source: string }) => {
  const open = source.indexOf("<style");
  const end = source.indexOf("</style>", open);
  if (open === -1 || end === -1) throw new Error("the component has no style block");
  const css = source.slice(source.indexOf(">", open) + 1, end);
  return <style>{css.replaceAll(/:global\(([^()]*)\)/g, "$1")}</style>;
};
