# Capacity and rate limits

## What the platform measures itself

- per-scope usage ledger: reservations, commits, releases against a rolling window
- limit events: every observed 429/503/auth failure with its retry deadline
- acquisition durations, used for ETA percentiles
- delivery attempts and fallbacks
- staging bytes and location counts

## What it cannot see

Requests retried *inside* an upstream SDK are invisible. When the platform has
acquisitions but no observed provider events, the dashboard reports
`telemetry_coverage: partial` rather than claiming complete coverage.

## Cooldown model

| Mode | On rate limit |
| --- | --- |
| `fixed` | `max(existing, now + fixed_cooldown, provider deadline)` |
| `adaptive` | also `now + min_interval` and exponential backoff `base·2^(n-1)` capped by `transient_max_wait`, never shortening a provider deadline |

A provider-supplied `Retry-After` (delta-seconds or HTTP date) is always honoured
verbatim, even beyond local caps. Telegram `parameters.retry_after` is applied to the
delivery queue only, never to the acquisition queue.

## Tuning

Start with a fixed cooldown equal to your provider's documented minimum, a daily
budget below the observed safe ceiling, and `max_concurrent: 1`. Raise the budget only
after watching `platform_provider_rate_limit_total` stay flat for a week.
