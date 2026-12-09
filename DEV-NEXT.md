# dev-next — the next-generation line of dx-common-go

`dev-next` carries the work that makes dx-common-go the one SDK for DX services (logging on `log/slog`, a sealed
public API, one way to do each thing). It is **not** merged into `dev` yet, because other teams build on `dev` and
the programme changes things they depend on.

| | `dev` | `dev-next` |
|---|---|---|
| Who builds on it | every team | the SDK programme |
| Feature branches start from | `dev` | `dev-next` |
| Pull requests target | `dev` | `dev-next` |

**Keeping it current.** `dev` is merged into `dev-next` regularly (never the other way round until promotion), and
any new code that arrives that way is brought up to the `dev-next` rules (for example zap → slog) in the same change.

**Building.** Services build against this line by having their sibling `../dx-common-go` folder on `dev-next` (the committed `replace` directive does the rest), or with a `go.work` that replaces dx-common-go with a `dev-next` checkout. Every `dev` service must still build against `dev-next`; that is checked before each sync is merged.

**Promotion.** When the programme is ready, `dev-next` is merged into `dev` in one reviewed pull request, after
which this file is deleted.

Details: dx-common-go-docs → *Next-gen SDK (dev-next)*, and cdpg-claude `claude-docs/next-gen/README.md`.
