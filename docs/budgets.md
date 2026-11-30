# Token & Cost Budgets (A-6)

Forge provides run-scoped token and monetary cost budgets to prevent runaway agent loops, accidental overspending, and unexpected API bills during automated and interactive workflows.

---

## Command-Line Flags

| Flag | Type | Description |
| :--- | :--- | :--- |
| `--max-cost <USD>` | `float` | Spend limit checked between model requests (e.g. `--max-cost 2.50`). |
| `--max-tokens <int>` | `integer` | Total token limit, including summarization, checked between model requests. |

---

## Configuration Reference

Budgets can be configured globally in `~/.config/forge/config.json` or locally in `.forge/config.json`:

```json
{
  "budget": {
    "max_cost": 5.00,
    "max_tokens": 100000
  }
}
```

---

## Unknown Pricing Safety Check (Exit Code 2)

Forge calculates cost from the input and output tokens the provider reports. Prices are in USD per million tokens. Saved rates override the corresponding catalog rates, and the catalog fills in missing rates for known models. A custom hosted model needs both rates to use a money limit.

When a cost budget is configured, Forge exits with **Exit Code 2** if the starting model lacks pricing. Interactive model switches and `/budget` also check that pricing is available. Without a cost budget, Forge can use an unpriced model and displays the cost as `n/a`. In JSON usage, `unpricedCalls` counts responses with unknown costs and `cost` is the subtotal of priced responses.

Set `models.<provider>/<model>.price_in` and `price_out` in `~/.forge/config.json` or enter the rates in setup. Historical cost records keep their saved amounts.

---

## Budget Enforcement Lifecycle & Overshoot Behavior

1. **Pre-Call Check**: Before every model call (main turn or summarization), Forge verifies that the current cumulative spend does not exceed the limit. If already exceeded, the call is blocked immediately.
2. **Turn Completion & Overshoot**: When an in-flight API call finishes and its usage exceeds the budget limit:
   - The response is received and recorded cleanly.
   - Forge halts the session with `budget_exceeded` before requesting another response. This includes a summarization call that reaches the limit.
   - If a billable response provides no token counts, the cost budget stops the run because Forge cannot verify the spend.
3. **80% Warning**: When cumulative usage crosses 80% of the configured budget, Forge emits a warning notice in the TUI or event stream.
4. **Exit Code 5 in Headless Mode**: When running headlessly (`forge run`), hitting a budget causes Forge to terminate with **Exit Code 5** (`budget_exceeded`), outputting JSON metadata indicating token and cost totals.

---

## Interactive TUI Commands

- **/cost** shows the session's input and output tokens, the compaction subset, and total cost. Remaining budget reflects usage during the current run. Forge flags active rates from the built-in catalog as estimates.
- **/budget [amount]**: Dynamically inspects or raises the active budget without restarting Forge (e.g. `/budget 10.00` or `/budget 200k`). Every budget change is recorded to the tamper-evident audit log.
- **Status Footer**: Real-time budget progress is visible in the status bar:
  - Cost budget: `$2.50/$10.00`
  - Token budget: `45k/100k tok`
