---
section: feature
---

### Find the API keys that nobody uses

- The API key table in the Console shows when each key was last used, so you can delete
  the keys that nothing uses.
- The Core records when each API key was last used, who created it, and when it last
  rotated. The Python, TypeScript, and C++ clients return these fields with each key. A
  key that was last used before the upgrade shows no last use until its next login.
