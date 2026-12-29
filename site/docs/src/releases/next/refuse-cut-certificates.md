---
section: minor
---

- The Core now refuses a certificate chain or a private key when a part of the text is
  cut off. Before, it skipped a cut certificate, so the next one in the chain, such as
  the CA, could take its place. The field shows that the text is damaged, and to copy it
  again. Certificates that you saved before do not change.
