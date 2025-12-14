# Table Usage & Architecture Verification

This document compares the current codebase implementation against the specific table usage requirements provided.

## 1. Core Write Tables (Write)

| Table | Requirement | Current Implementation | Status |
| :--- | :--- | :--- | :--- |
| **`matomo_log_visit`** | Store session info. **UPSERT** to accumulate time/actions. | **Blind INSERT**. <br> - `visit_total_actions` hardcoded to 1.<br> - `visit_total_time` not calculated.<br> - Overwrites instead of accumulating. | ❌ **Incomplete** (Logic Gap) |
| **`matomo_log_link_visit_action`** | Store details of actions. **INSERT**. | **INSERT**. <br> - Missing `referrer` fields.<br> - Missing `pageview_position`. | ⚠️ **Partial** (Missing Fields) |
| **`matomo_log_action`** | Dictionary table. **SELECT (Check) -> INSERT**. | **Blind INSERT**.<br> - Relies on `fnv` hash of content.<br> - No LRU Cache.<br> - No Check-if-exists logic. | ⚠️ **Partial** (Performance Risk) |
| **`matomo_log_conversion`** | Goal conversions. | **Not Implemented**. | ❌ **Missing** |
| **`matomo_log_conversion_item`** | Ecommerce items. | **Not Implemented**. | ❌ **Missing** |

## 2. Auxiliary Write Tables (Optional)

| Table | Requirement | Current Implementation | Status |
| :--- | :--- | :--- | :--- |
| **`matomo_tracking_failure`** | Record failures (invalid idsite, auth). | **Not Implemented**. <br> - Failures are logged to file/stdout only. | ❌ **Missing** |

## 3. Configuration Read Tables (Buffered/Cached)

| Table | Requirement | Current Implementation | Status |
| :--- | :--- | :--- | :--- |
| **`matomo_site`** | Validate `idsite`, get config (IP exclude, timezone). | **Not Implemented**.<br> - Accepts any `idsite` (basic int parsing). | ❌ **Missing** |
| **`matomo_site_url`** | Validate URL domain aliases. | **Not Implemented**. | ❌ **Missing** |
| **`matomo_option`** | Global config (privacy, token auth rules). | **Not Implemented**. | ❌ **Missing** |
| **`matomo_goal`** | Auto-match goals. | **Not Implemented**. | ❌ **Missing** |
| **`matomo_user_token_auth`** | Auth tokens. | **Not Implemented**. | ❌ **Missing** |
| **`matomo_custom_dimensions`** | Custom dimension definitions. | **Not Implemented**. | ❌ **Missing** |

## 4. Architecture & StarRocks Adaptation

### ID Generation Strategy
- **Requirement**: "Snowflake algorithm (int64) or Redis issuer" to replace MySQL AUTO_INCREMENT.
- **Current**:
    - `EventID`: Random UUID string (`uuid.NewString()`).
    - `VisitID`: FNV Hash (uint64) of `idsite|visitorId|date`.
    - `ActionID`: FNV Hash (uint64) of content (URL/Name).
    - `LinkID`: FNV Hash (uint64) of `EventID`.
- **Verdict**: **Does not match requirement**. Uses deterministic hashing instead of Snowflake. Hashing is stateless but creates collision risks for very large datasets (though 64-bit FNV is reasonably safe). UUID for EventID is standard but not Snowflake (time-ordered int64).

### Dictionary Caching (`log_action`)
- **Requirement**: Memory LRU Cache (Hash -> ID) to reduce StarRocks point lookups.
- **Current**: **None**.
- **Verdict**: Critical architectural gap. High traffic will hammer StarRocks with redundant INSERTs for common actions (like "Homepage").

### Update Logic (`log_visit`)
- **Requirement**: Micro-batching w/ UPSERT semantics.
- **Current**: Batching exists (`ingest.Batcher`), but **UPSERT semantics are broken**. The code constructs a full row with `count=1` and inserts it. On a Primary Key table, this reset the counter instead of incrementing it.
