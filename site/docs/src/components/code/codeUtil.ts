// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const timers = new WeakMap<Element, ReturnType<typeof setTimeout>>();

export const addCodeButtonListeners = (): void => {
  const handleCopy = (button: Element) => {
    const code = button.parentElement?.querySelector("code");
    if (code == null) return;
    navigator.clipboard
      .writeText(code.innerText)
      .then(() => {
        const copy = button.querySelector(".copy") as HTMLElement;
        const check = button.querySelector(".check") as HTMLElement;
        if (copy == null || check == null) return;
        copy.style.display = "none";
        check.style.display = "block";
        clearTimeout(timers.get(button));
        timers.set(
          button,
          setTimeout(() => {
            copy.style.display = "block";
            check.style.display = "none";
          }, 1000),
        );
      })
      .catch(console.error);
  };

  // Use event delegation - one listener handles all code buttons
  document.addEventListener("click", (e) => {
    const button = (e.target as Element).closest(".astro-code-wrapper button");
    if (button) handleCopy(button);
  });
};
