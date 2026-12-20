# HTTP API

All application endpoints use `/api/v1`, except the [MCP endpoint](#mcp-endpoint). Amounts and rates are decimal strings, dates are `YYYY-MM-DD` in Asia/Dhaka, and audit timestamps are UTC instants. New timestamps use the fixed-width form `2006-01-02T15:04:05.000000000Z`; older rows may have fewer fraction digits. Authentication uses the `sf_session` HTTP-only cookie. Send `Content-Type: application/json` and `X-CSRF-Protection: 1` on every write, including login. Browser requests must use the configured `APP_ORIGIN`; no cross-origin client access is enabled.

Every financial or settings mutation requires an `Idempotency-Key` header of 1–128 characters. Reuse the key only when retrying the exact same request. Keys and their stored responses are kept for 30 days; a retry within that window replays the first response, and after it the key counts as new, so do not retry a write older than 30 days. Corrections and metadata edits include the previously read `version`. A wallet has two versions: `version` changes only with its metadata (name, details, credit limit, archive status), so recording activity never makes a rename stale; `balance_version` changes with every balance effect and guards adjustments. A wallet edit's key covers only its editable fields, `id`, and `version`, so a retry that echoes refreshed read-only fields such as `balance` still replays. Lists of transactions and audit events page by cursor; see [Lists](#lists).

## Errors

Every error response, except those described under [MCP endpoint](#mcp-endpoint), is JSON: `{"error":{"code":"<code>","message":"<human text>","field":"<input name>"}}`. `field` is present only when one input field is at fault; it uses the JSON field name (for example `amount`, `rate`, `wallet_id`, `limit`). Messages are fixed, human-readable text that never echoes submitted values; clients should branch on `code` and may show `message`. See ADR 0008.

| Code | Status | Meaning and client action |
| --- | --- | --- |
| `validation_failed` | 400 | The request or one field is invalid. Fix the input. |
| `rate_required` | 400 | A USD amount needs a rate and no default is set. Enter a rate or set one in Settings. |
| `archived_wallet` | 400 | The change would use an archived wallet or change its balance. |
| `archived_category` | 400 | The change would newly use an archived category. Choose an active one or unarchive it. |
| `not_correctable` | 400 | Opening balances and adjustments cannot be corrected or voided. Record a new adjustment. |
| `unauthenticated` | 401 | No valid session, or the login email or password is wrong. Sign in. |
| `forbidden` | 403 | CSRF header or origin check failed. |
| `not_found` | 404 | The record, a referenced wallet (with `field`), or the API route does not exist. |
| `method_not_allowed` | 405 | The route exists but not for this method; see the `Allow` header. |
| `stale_version` | 409 | The record changed since it was read. Reload and retry with the new `version`. |
| `idempotency_key_reused` | 409 | This `Idempotency-Key` was used for a different request. Send a new key. |
| `duplicate_name` | 409 | A category with this name and type exists. |
| `already_settled` | 409 | The bill was already paid or skipped, or the record was already voided. |
| `unsupported_media_type` | 415 | Send `Content-Type: application/json`. |
| `rate_limited` | 429 | Too many failed logins from this client or for this account; wait for `Retry-After` seconds (ADR 0009). |
| `internal` | 500 | Unexpected server fault. Retry later with the same `Idempotency-Key`, which cannot apply a write twice. |

Unauthenticated requests to any `/api/v1` path, including unknown ones, get 401 before routing.

Every API and `/healthz` response carries an `X-Request-ID` header. The server logs one structured line per request with that ID, the method, the matched route pattern (for example `PUT /api/v1/wallets/{id}`), the status, the duration, and the acting user's ID. It never logs bodies, cookies, other headers, record IDs from the path, or query values. Quote the request ID when reporting a problem.

## Endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/login` | Email and password login. |
| POST | `/logout` | Revoke this session. |
| GET | `/me` | Current user profile. |
| GET | `/summary` | Home screen figures in one read; see below. |
| GET, POST | `/wallets` | List wallets or create one with an opening balance. |
| GET | `/wallets/{id}` | Read one wallet. |
| PUT | `/wallets/{id}` | Update name, details, credit limit, or archive status with the wallet's `version`. Type and currency are immutable. |
| POST | `/wallets/{id}/adjust` | Set a target `balance` with `balance_version`, `reason`, and an optional `balance_formula`. For credit cards, the target means debt owed. |
| GET, POST | `/transactions` | List records (see [Lists](#lists)) or create income, expense, or transfer. |
| GET | `/transactions/{id}` | Read one record's current revision, with `voided`, `actor_email`, and `created_at`. |
| PUT | `/transactions/{id}` | Correct a record with its current `version` and an optional `reason`. |
| POST | `/transactions/{id}/void` | Reverse a record with `version` and `reason`. |
| GET | `/transactions/{id}/history` | Read all preserved revisions and author emails. |
| GET, PUT | `/settings` | Read defaults or set `rate` with `version`. |
| GET, POST | `/categories` | List categories, archived ones included with `archived` true, or create one with `name` and `type` (`income` or `expense`). Writes require an idempotency key. |
| PUT | `/categories/{id}` | Rename a category with `name` and the `version` it was read at. Its ID and type never change, so its records show the new name. A stale version returns `stale_version`; a name used by another category of the same type returns `duplicate_name`. |
| POST | `/categories/{id}/archive`, `/categories/{id}/unarchive` | Archive or unarchive a category with an empty JSON object `{}` and an idempotency key. No `version` is needed: repeating either changes nothing and returns the category as it is. The Others defaults cannot be archived. |
| GET | `/monthly?month=YYYY-MM` | Read spending, category shares, and target. Omit the month for the current Asia/Dhaka month. A month without its own target shows the latest earlier saved target; reading never writes. |
| PUT | `/monthly/{month}/target` | Set one BDT `amount` with the current target `version` and an idempotency key. Zero is allowed. |
| GET, POST | `/schedules` | List or create recurring bills. A new schedule may start at most 366 days before today (Asia/Dhaka), which bounds its catch-up of past bills. |
| GET | `/schedules/{id}` | Read one recurring bill. |
| PUT | `/schedules/{id}` | Change future bill details or active status, with `version`. Start date and frequency are immutable. |
| GET | `/bills/due` | Materialize and list unpaid occurrences through today. |
| GET | `/bills?status=due\|paid\|skipped` | List stored occurrences by status (default `due`) with `limit` and `offset`. `due` materializes like `/bills/due` and lists oldest first; `paid` and `skipped` are plain reads, newest first, and paid bills carry `transaction_id`. |
| GET | `/bills/upcoming?days=N` | Occurrences of active schedules dated after today through today plus `N` days (1–366, default 30), earliest first, at most 200. Computed on each read and never stored, so they have no `id`. |
| POST | `/bills/{id}/confirm` | Record payment with optional `date` (defaults to the due date), `amount`, `amount_formula`, `wallet_id`, `rate`, and `note`. |
| POST | `/bills/{id}/skip` | Skip an unpaid occurrence with a `reason`. |
| GET | `/audit` | Read wallet, schedule, bill-status, and settings changes, newest first (see [Lists](#lists)). |

## Lists

`GET /transactions` and `GET /audit` return a page `{"items":[...],"next_cursor":"..."}` when the request opts in with `page=cursor`, a `cursor`, or (for transactions) any filter. `limit` is 1–200 (default 100). To read the next page, send the previous page's `next_cursor` unchanged as `cursor`, with the same filters; `next_cursor` is `null` on the last page. A cursor is opaque: it encodes the position of the last item, not an offset, so records added while paging never make a page repeat or skip a record, and deep pages cost the same as the first. A record corrected while paging moves to its new position, as it would in a fresh list. An unreadable cursor returns `validation_failed` on `cursor`, and `offset` is refused on a cursor-paged request.

Transactions are ordered by `date`, then by the time of the current revision, newest first; records written at the same instant keep their write order. Filters combine: `wallet_id` matches records that name the wallet as source (`wallet_id`) or destination (`to_wallet_id`), and for a bank wallet also the records made with its linked debit cards, because those move its balance; for a debit card it matches only the card's own records. `kind` is `income`, `expense`, `transfer`, `opening`, or `adjustment`; `category_id` matches the resolved category (legacy records count as Others); `from` and `to` are inclusive dates; voided records are left out unless `include_voided=true`. An unknown wallet or category matches nothing. The audit list takes only `cursor` and `limit`.

Deprecated: without those parameters both lists keep their original answer, a bare JSON array paged with `limit` and `offset` (0 or more), which includes voided records. Offset pages shift when records are added and cost more the deeper they go; new clients should use cursors.

## Financial behavior

Income and expense inputs accept `category_id`; on create, omission or an empty value selects the matching Others category. On a correction, an omitted or empty `category_id` keeps the record's prior category, as an omitted rate does; send the Others ID (`others-expense` or `others-income`) to move a record to Others. A category of the wrong type is rejected, as is a category on a transfer. Transaction revisions preserve category corrections. Old records without a stored category resolve to Others without rewriting stored history. Schedule inputs also accept an expense `category_id`; occurrences snapshot it and confirmed expenses inherit it. Category names are returned unchanged, with no display formatter required.

Monthly responses contain `month`, decimal-string `spent`, `target` (`amount`, `version`, and `inherited_from` when the amount comes from an earlier month), and expense `categories` (`category_id`, `name`, `archived`, `spent`, `percentage`). An empty target amount means unset. Percentages use total actual monthly spending, not the target; zero-spending months return zero shares. Every active expense category is included, even when unused; an archived one is included only in months where it has spending. Totals cover every matching latest non-voided expense, regardless of transaction pagination. A month without its own saved target shows the latest earlier month's saved target, computed on each read (ADR 0010), so a later edit to that earlier month flows into it until the month gets its own target. Such a month reports `version` 1; send that version to save its first target.

The Go record structs in `internal/ledger`, the list filters and pages in `internal/app`, and the small request bodies in `internal/httpapi/routes.go` are the field contract (see ADR 0013). Create an expense with `kind`, `wallet_id`, `amount`, `date`, and optional `note` and `rate`. Transfers also take `to_wallet_id` and an optional `received_amount`. Same-currency transfer amounts must match. Cross-currency transfers preserve the actual sent and received amounts; their selected rate is a recorded reference, not a promise that a provider paid exactly that amount. Record transfer fees as separate expenses.

An amount may carry the calculation that produced it (ADR 0014): `amount_formula` and, on transfers, `received_amount_formula` on transaction create and correct; `amount_formula` on `/bills/{id}/confirm`; `opening_balance_formula` on wallet create, stored on the opening record as its `amount_formula`; and `balance_formula` on `/wallets/{id}/adjust`, stored on the adjustment as `balance_formula` because an adjustment's `amount` is the difference, not the typed target. Each is optional and at most 200 bytes. The grammar is plain decimal numbers (`12`, `12.50`, `.5`), `+ - * /`, unary minus and plus, and parentheses; a leading `=`, `×`/`x`/`X` for `*`, `÷` for `/`, the Unicode minus, and thousands commas are accepted. Anything else, such as `1e3`, `0x10`, `2^3`, `sqrt(4)`, implicit multiplication (`2(3)`), or a division by zero, is rejected. The server evaluates the formula exactly, rounds half away from zero to two decimals, and returns 400 `validation_failed` on the formula's field unless the result equals the saved amount (the received amount, the opening balance as entered, or the typed target balance). Formulas are stored and returned in canonical form, with one space around each binary operator and ASCII operators (`120 + 45.50 + 300 * 2`), in record reads, lists, and history. On a correction, an omitted formula keeps the prior revision's formula only while it still equals the corrected amount; otherwise the corrected revision has none. Schedules, credit limits, and monthly targets take only the resulting amount.

An archived wallet keeps its balance. New records, new schedules, and adjustments cannot use it. A correction may keep a record on an archived wallet only when that wallet's balance stays the same, for example a note, date, category, or USD rate fix; changing its amount there, or moving a record onto an archived wallet, returns `archived_wallet`. Moving a record off an archived wallet onto an active one, and voiding, stay available as the explicit ways to repair a mistaken record on an archived wallet. A schedule on an archived wallet can still be edited or deactivated while its wallet is unchanged, but it cannot be moved onto, or reactivated on, an archived wallet.

An archived category keeps its ID, name, type, and every record, revision, schedule, and bill that names it (ADR 0016); its name stays taken within its type. A new income or expense, a correction that moves a record onto it, a new schedule, and moving or reactivating a schedule onto it return `archived_category` on `category_id`. A correction that keeps the record's category, a void, a schedule edit or deactivation that keeps its category, and confirming a bill that already came due stay available. Archiving does not pause schedules. Archiving changes `version`, so a rename read before it returns `stale_version`.

The system rate is initially unset rather than populated with an invented market rate. A rate is required only when a value is converted: a USD income or expense (for its `bdt_amount`) and a cross-currency transfer without `received_amount`. A USD-to-USD transfer, or a cross-currency transfer that gives both amounts, needs no rate; when none is given it snapshots the default rate if one is set. Without any rate, such a transfer's `bdt_amount` is the received amount when BDT is received and empty for USD to USD. An omitted rate on a correction retains the prior transaction's rate. A transfer recorded without a rate stays without one while its wallets are unchanged and nothing needs converting. Opening balances and adjustments are reconciliation records, not converted income or expenses; correct them with a new adjustment rather than rewriting or voiding them. Correcting or voiding one returns 400 `not_correctable` at any version. Correcting or voiding an already voided record returns 409 `already_settled`.

A debit card is created with `bank_wallet_id`, the active bank wallet it draws from, and takes that wallet's currency. It has no balance of its own: an opening balance or adjustment is rejected, its `balance` is 0.00, and records made with it keep the card as `wallet_id` while moving the bank wallet's balance. A transfer between a card and its own bank is rejected on `to_wallet_id`. The link cannot change. A debit card without `bank_wallet_id` predates this rule (ADR 0011): it keeps its recorded balance and history, but new income, expenses, incoming transfers, and schedules on it are rejected; corrections and voids of its records, transfers out of it, and an adjustment to zero stay available so it can be drained and replaced by a linked card.

Credit wallets return `debt` and `available_credit`; their cash `balance` is zero so clients cannot accidentally count borrowed credit as owned money. A negative debt means a card is overpaid. Cash wallets may go negative because manual records can be incomplete or entered out of order. The backend bounds individual amounts and final wallet balances to 9,000,000,000,000 minor units.

`GET /summary` returns `today` (Asia/Dhaka), `totals` (one entry each for BDT and USD with `cash`, `card_debt`, and `available_credit`), `month` (`month`, `spent`, and `target` for the current month, as in `/monthly`), `bills` (`due_count`, `oldest_due_date`, `next_due_date`), `recent` (the five most recent records, ordered like `/transactions`), and `legacy_debit_cards`. Cash is the balance of every non-credit wallet, archived ones included because an archived wallet keeps its balance; linked debit cards have no balance, and a legacy unlinked debit card's own balance is counted until drained. Card debt and available credit sum the credit cards; a negative debt is an overpayment. `due_count` counts unpaid occurrences through today, including ones not yet stored, and `oldest_due_date` is the earliest of them; `next_due_date` is the first occurrence after today within 90 days. The summary reads only; it never stores occurrences or targets.

Omitted and empty recurring-payment amounts both use the occurrence's expected amount. If the payment wallet uses a different currency from the scheduled wallet, an explicit actual amount is required instead. Explicit zero, negative, or malformed amounts are rejected. Editing a schedule snapshots already-due occurrences before applying future changes. Deactivation stops new occurrence generation; reactivation catches up unpaid dates from at most 366 days before today (Asia/Dhaka), the same window a new schedule may start in. Voiding a payment reopens its occurrence. Changes to confirmed transaction amounts retain the linked occurrence and its original expected amount.

ENV changes take effect when the container is recreated; a plain restart keeps the old values. Startup removes sessions for removed or changed credentials so later restoring a user cannot resurrect a revoked session. Sessions expire after seven days. Database profile rows remain for historical attribution.

HTTPS origins require secure cookies (`ALLOW_INSECURE_COOKIES=false`); insecure cookies are only accepted for HTTP development origins. The unauthenticated `/healthz` endpoint performs a bounded SQLite read and returns 200 with `status: ok` or 503 with `status: unavailable`. It does not prove disk write capacity or backup availability.

## MCP endpoint

`POST /mcp` speaks the Model Context Protocol over Streamable HTTP, without sessions and with plain JSON answers. It answers 404 to every method when no tokens are configured. See ADR 0017, and the README for issuing tokens.

Send `Authorization: Bearer <token>`, `Content-Type: application/json`, and `Accept: application/json, text/event-stream`. No cookie, CSRF header, or `Idempotency-Key` is read. These refusals come before the protocol and use the error envelope above:

| Status | Code | Meaning |
| --- | --- | --- |
| 400 | `validation_failed` | The body is over 32 KB or is not one JSON object. JSON-RPC batches are refused. |
| 401 | `unauthenticated` | The token is missing, malformed, unknown, or expired, its member is no longer allowed, or the `Origin` is not the app's own. The response does not say which. |
| 404 | `not_found` | No tokens are configured, or the path is below `/mcp/`. |
| 405 | `method_not_allowed` | Only `POST` is accepted. |
| 429 | `rate_limited` | The token made 60 requests within the last minute, the handshake included; wait for `Retry-After` seconds. |

Past these checks the answers are the protocol's, so do not expect the envelope. A `Content-Type` other than `application/json` is 415. An `Accept` header without both types, malformed JSON-RPC, an unknown method, or an unsupported protocol version is refused with a 4xx status, usually 400 in plain text. An accepted notification is 202 with no body. These messages can repeat parts of the request.

| Tool | Input | Result |
| --- | --- | --- |
| `list_wallets` | none | `wallets`: each active wallet's `id`, `name`, `type`, and `currency`, with `balance`, or `debt` on a credit card. Cards also have `card_type`. A linked debit card has `bank_wallet_id` instead of a balance; if that bank wallet is archived, it is missing from the list and the card cannot be used for spending. Account details are never included. |
| `list_categories` | optional `type`: `income` or `expense` | `categories`: each active category's `id`, `name`, and `type`. |
| `add_expense` | `amount`, `wallet`, `request_id`; optional `date`, `category`, `note`, `rate` | The expense's `id`, `date`, `amount`, `wallet_id`, `category_id`, `bdt_amount`, and `rate` when it has one. |
| `record_transfer` | `amount`, `from_wallet`, `to_wallet`, `request_id`; optional `date`, `note`, `received_amount`, `rate` | The transfer's `id`, `date`, `amount`, `from_wallet_id`, `to_wallet_id`, `received_amount`, and `rate` and `bdt_amount` when it has them. Use it to repay a credit card and to exchange BDT and USD. |
| `list_records` | optional `kind`, `from`, `to`, `cursor` | `records`: up to 50 current records in the order of `GET /transactions`, each with `id`, `version`, `kind`, `date`, `amount`, and `wallet_id`, and with `to_wallet_id`, `received_amount`, `category_id`, `rate`, `bdt_amount`, and `note` when it has them. `next_cursor` is present when older records remain. Voided records are left out. |
| `correct_record` | `id`, `version`, `request_id`, and at least one of `amount`, `wallet`, `to_wallet`, `date`, `category`, `note`, `received_amount`, `rate`; optional `reason` | The corrected record, in the form `list_records` uses, with its new `version`. |

The tools that write follow the same financial rules as `POST /transactions` and `PUT /transactions/{id}`, and the author is the token's member. There is no tool to void a record; use the app.

- Amounts and rates are decimal strings. A JSON number is refused. `amount` is in the currency of the wallet that the money leaves, and `received_amount` in the currency of the wallet it reaches. `rate` is BDT per USD and follows the rules above, with the default rate when it is omitted.
- `date` is today in Asia/Dhaka when omitted. A retry of a call that recorded nothing uses the day of the retry, so send the date if a retry may come after midnight. `category` is Others when omitted. An empty optional field counts as omitted.
- A wallet or category is given by its ID or by its exact name, ignoring case. Names are compared as sent, without Unicode normalization; if a name that looks right is not found, use the ID from `list_wallets` or `list_categories`. An ID comes before a name. A name is looked up among active records first, so an archived record with the same name does not matter; a name that only archived records have returns the archived error. When several active records have the name, nothing is recorded, and the message ends with `Matches:` and a JSON array of their `id`, `name`, `type`, `card_type`, and `currency`. A linked debit card is a wallet of its own here: naming it records the card and moves its bank wallet's balance.
- `correct_record` keeps the recorded value of every omitted or empty field, except `note`, which an empty string clears. The prior version stays in the record's history. A stale `version` is refused: read the record again and decide again. A voided record is refused as voided at any version. Changing `wallet` to one in another currency needs a new `amount`. When `received_amount` is omitted, a transfer within one currency receives its corrected amount, a transfer between currencies keeps the received amount it had, even with a new `rate`, and a transfer whose currencies change converts at the rate.
- `request_id` is a UUID in the usual hyphenated form, in any letter case. Generate a new random one for each expense, transfer, or correction. When a call fails without a clear answer, repeat it with the same `request_id` and exactly the same arguments: the first result is returned, and nothing new is recorded, even if midnight passed or a wallet or category was renamed or archived since. The same `request_id` with any other argument or tool is refused, even when only the wording differs, such as `100.00` for `100`. IDs are shared by a member's tokens, kept for 30 days, and separate from the `Idempotency-Key` values of `/api/v1`. A refused call does not use up its ID.
- Each token can make 30 write calls in any 60 minutes, including retries and calls refused by the rules above, besides the 60 requests a minute. After that the tool returns `isError` with the number of seconds to wait; reads still work.

A tool that fails returns a result with `isError` and a fixed message. In the tools that write, the message starts with the input at fault when there is one, such as `from_wallet: Wallet not found.` An unexpected fault only says that something went wrong, and in the tools that write, to try again with the same `request_id` and arguments. Arguments that do not match the tool's input also return `isError`, with a message that describes the mismatch and can name the submitted fields. An unknown tool is a JSON-RPC error instead.

The server logs one `mcp tool call` line per `tools/call` request that passes the checks above, with the token's name, the tool, the result, and the request's `X-Request-ID`, which is not the `request_id` argument. It never holds arguments, names, or amounts. A call refused before it reaches a tool is logged as tool `unknown` with result `invalid_arguments`, or `canceled` if the client disconnected first. A `canceled` call never ran; a call whose client disconnected while its tool was running is logged with that tool's real result. After `ok`, the record of a write exists; after a refusal, that call recorded nothing; after `internal`, repeat the call with the same `request_id` to find out.
