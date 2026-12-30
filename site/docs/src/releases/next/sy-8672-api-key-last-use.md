---
section: feature
---

### Find the API keys that nobody uses

- The API key table in the Console shows when each key was last used, so you can delete
  the keys that nothing uses. After an upgrade, a key shows "Never used" until it logs
  in again.
- The Core records when each API key was last used, who created it, and when it last
  rotated. The Python, TypeScript, and C++ clients return these fields with each key.
