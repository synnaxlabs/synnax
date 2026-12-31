// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** Makes each heading anchor on the page copy the URL of its heading when clicked. */
export const bindHeadingAnchors = (): void => {
  for (const anchor of document.querySelectorAll<HTMLAnchorElement>(
    ".heading-anchor",
  )) {
    if (anchor.previousElementSibling?.classList.contains("no-link"))
      anchor.style.display = "none";
    anchor.addEventListener("click", () => {
      const [page] = window.location.href.split("#");
      navigator.clipboard
        .writeText(`${page}${anchor.getAttribute("href") ?? ""}`)
        .catch(console.error);
    });
  }
};
