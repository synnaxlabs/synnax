---
section: breaking
topic: Import and export
---

- When a project export leaves out a link, such as a tab with a range, the Console now
  shows a warning that names it. In Python, `client.projects.export` returns these
  links. In TypeScript, it returns an object with the bytes in `stream` and the links in
  `unnamed`. Before, it returned the stream alone.
