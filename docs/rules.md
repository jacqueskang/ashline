# Ashline Rules Reference (`ASH1xx` / `ASH2xx`)

Every recommendation emitted by `ashline analyze` carries a stable, permanent rule code modeled after static analysis tools (e.g., Ruff, ShellCheck, Checkov), alongside its human-readable `rule_id` in JSON output.

- **`ASH1xx` — Tier 1 (Optimization and Waste Reduction)**: Operational findings and optimization candidates to check first. Evaluate model changes on your own samples before switching production traffic.
- **`ASH2xx` — Tier 2 (Test Quality First)**: Higher-ROI candidates involving a model tier, reasoning effort, or hosting trade-off. Always evaluate on your own samples before switching production traffic.
- **`ASH3xx` — Reserved**: Future rule categories.

## Stability Contract

1. **Dual-track output**: JSON reports include both `"rule_code"` (e.g. `"ASH101"`) and `"rule_id"` (e.g. `"lossless_upgrade"`).
2. **Never reused or renumbered**: Retired rule codes remain permanently reserved and are never reassigned to new rules.
3. **Single source of truth**: All metadata and execution order live in [`cli/internal/recommend/rules.go`](../cli/internal/recommend/rules.go), with one self-contained file per rule (`rule_ash*.go`).

## Suppressing Rules (`--ignore`)

Pass a comma-separated list of rule codes or `rule_id`s (case-insensitive) to suppress rules that are intentional for your workload:

```bash
# Ignore Batch API and cross-provider hosting suggestions
ashline analyze ./otel-traces.jsonl --ignore ASH105,ASH203

# Or using rule_id names
ashline analyze ./otel-traces.jsonl --ignore batch_api,cross_provider_switch
```

Unknown codes or IDs return an error so typos never fail silently.

---

## ASH101 — lossless_upgrade

- **Tier**: 1 (Safe Quick Win)
- **What it detects**: A newer, same-provider `lossless_replacement` model with compatible capabilities (context window, tool calling, structured outputs) that is either **cheaper** than your current model or the **same price** (for `≥ 10` calls).
- **Savings estimate**: `current_cost - replacement_cost` (positive USD & percentage when cheaper; no savings amount when same-price).
- **When to ignore**: You are pinned to a specific dated snapshot for compliance, eval reproducibility, or negotiated contract pricing.

## ASH102 — deprecated_model

- **Tier**: 1 (Safe Quick Win)
- **What it detects**: Active traffic (`≥ 10` calls) on a model marked `deprecated` in the daily model intelligence pack, with its retirement date and recommended migration target. Automatically skipped when `ASH101` already emitted a cheaper or same-price drop-in upgrade.
- **Savings estimate**: None (reliability / retirement risk alert).
- **When to ignore**: Only temporarily while an active migration is in progress before the retirement date.

## ASH103 — prompt_caching

- **Tier**: 1 (Safe Quick Win)
- **What it detects**: Groups with `≥ 10` calls averaging `≥ 1,000` input tokens (and meeting the model's `min_cache_tokens`) whose observed cache hit rate is `< 20%`, on models that support prompt caching discounts.
- **Savings estimate**: Conservative estimate assuming `50%` of total input tokens could be served from cache at `cached_input_per_1m` instead of `input_per_1m`.
- **When to ignore**: Your prompts are genuinely unique per request with no shared system prompt, instructions, or document prefix.

## ASH104 — cache_write_overhead

- **Tier**: 1 (Waste Reduction)
- **What it detects**: Groups with `≥ 10` calls where prompt cache **write premiums** (`cache_write_per_1m - input_per_1m`) exceed observed cache **read savings** by at least `$1.00`.
- **Savings estimate**: Net cache overhead (`write_premium - read_savings`).
- **When to ignore**: Expected during short burst windows or one-off warm-up runs where prefixes will be reused heavily later.

## ASH105 — batch_api

- **Tier**: 1 (Safe Quick Win)
- **What it detects**: Workloads with `≥ 50` calls, `< 50%` streaming rate, and `≥ $0.10` estimated spend on models that support asynchronous Batch API discounts. Calls without streaming metadata count toward the upper bound of the streaming rate.
- **Savings estimate**: `current_cost * (batch_discount_pct / 100)` (commonly `50%`).
- **When to ignore**: The feature is interactive / user-facing and requires real-time synchronous responses.

## ASH106 — long_context_tier_cliff

- **Tier**: 1 (Waste Reduction)
- **What it detects**: Models with tiered long-context pricing where `≥ 5` individual requests crossed `long_context_threshold_tokens` (for example, `> 200K` input tokens), adding at least `$1.00` in surcharge compared to standard-tier rates.
- **Savings estimate**: Extra spend incurred above the standard tier on requests that crossed the threshold.
- **When to ignore**: Those requests genuinely require full long-context recall and cannot be chunked, retrieved (RAG), or summarized.

## ASH107 — excessive_retries

- **Tier**: 1 (Waste Reduction)
- **What it detects**: Any group with `≥ 10` calls exhibiting high failure rates (`≥ 5` failed calls and `≥ 5%`) or high retry rates (`≥ 5` retries and `≥ 15%` retries per call). The OTLP input path uses observed model-call failures with reported token counts. It does not infer retry counts from child HTTP spans. The failure rule can run for models absent from the pricing catalog.
- **Savings estimate**: Token-priced failed calls only (when failed events include token counts); excluded otherwise to avoid guessing.
- **When to ignore**: Expected transient incident already resolved or synthetic fault-injection tests.

## ASH201 — downgrade_candidate

- **Tier**: 2 (Verify Quality First)
- **What it detects**: Flagship, reasoning, or mid-tier workloads with `≥ 10` calls where a lower-tier candidate saves `≥ 30%` and matches the observed context and capability requirements (candidates are constrained to one tier down in the model intel pack). Stepping down to `mid` (e.g., `Opus → Sonnet`) has no output-length cap; stepping down to `mini`/`nano` requires average visible output (excluding reasoning tokens) `≤ 300` tokens. Validate tool calling and structured output on your workload when those requirements are absent from telemetry.
- **Savings estimate**: `current_cost - candidate_cost` (USD & percentage).
- **When to ignore**: Output quality, nuance, or reasoning depth on your eval set requires the larger model tier.

## ASH202 — overthinking_effort

- **Tier**: 2 (Verify Quality First)
- **What it detects**: Reasoning models with `≥ 2` effort levels and `≥ 10` reasoning calls where visible output averages `≤ 150` tokens and hidden reasoning tokens account for `≥ 50%` of total output tokens.
- **Savings estimate**: None (directional tuning suggestion with observed effort breakdown).
- **When to ignore**: Hard coding, math, or multi-step planning tasks where heavy internal reasoning is intentionally required.

## ASH203 — cross_provider_switch

- **Tier**: 2 (Verify Quality First)
- **What it detects**: Workloads with `≥ 10` calls where hosting the same canonical model on another active, compatible provider saves at least `$1.00` and `≥ 15%`. Respects `--exclude-providers`.
- **Savings estimate**: `current_cost - alternate_host_cost` (USD & percentage).
- **When to ignore**: You have data residency, compliance, latency, quantization, or cloud commit requirements tying you to the current host.
