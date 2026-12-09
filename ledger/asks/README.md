# Asks (frozen)

Frozen history: don't add files here. Since 2026-12-09 the owner's asks live in cerebro's archive
DB (cerebro ADR 0013). Every ask file here was imported into it that day by
`cerebro ledger import`, under the same id. The asks still open then were moved to
[closed/](closed/) with a `closed: cerebro-ask-<id>` line: they stay open in cerebro and are
answered there.

- File an ask: `cerebro ask new "<the question>" …`, or the `cerebro_ask_new` MCP tool. The
  `cerebro-ledger` skill has the rules.
- See or answer one: Today, `cerebro ask list <repo>`, `cerebro ask show <id>`,
  `cerebro ask answer <id> "<answer>"`.
