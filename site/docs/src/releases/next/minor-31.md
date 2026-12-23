---
section: minor
---

- The TypeScript client has best-effort support in React Native apps built with Expo 58
  or later. Without `crypto.getRandomValues`, `new Synnax()` names the polyfill to
  install, and a download without stream support says which `fetch` to use. A Core that
  the app cannot reach gives `Unreachable`, and an upload of a `ReadableStream` sends
  its bytes. Before, the upload sent the text `[object ReadableStream]`. See
  [TypeScript client support](/reference/client#typescript-client-support).
