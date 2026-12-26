# jjjunior

Runs coding agents on issues from GitLab or GitHub: one implements, CI verifies, a second reviews adversarially, and a human has the final say.

It is being rewritten in Go and cannot run yet. [SPEC.md](SPEC.md) is the source of truth. So far there are the provider and harness interfaces and the lane inference.

```sh
pnpm nx run jjjunior:typecheck
pnpm nx run jjjunior:test   # fails below 90% coverage
```
