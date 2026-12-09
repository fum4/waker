# Decision log (frozen)

Frozen history: don't add files here. Since 2026-12-09 operational decisions live in cerebro's
archive DB (cerebro ADR 0013). Every entry here was imported into it that day by
`cerebro ledger import`, under the id `imp_<file stem>`; the files stay because docs link to them,
and are never edited.

- Record a decision: `cerebro decide "<the decision>" --tier log|flag|ask --reversible yes|no`, or
  the `cerebro_decide` MCP tool. The `cerebro-ledger` skill has the rules.
- Find one: `cerebro search <words>`, `cerebro decisions <repo>`.
- A lasting architectural decision is still an ADR in git, in `docs/decisions/NNNN-<slug>.md` (none yet).
