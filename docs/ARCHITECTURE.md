# Architecture

## 1. Problem

The HLD describes a bus flash sale where demand for checkout is far larger than the
number of seats. If every interested rider is allowed to create a payment at once, the
PSP becomes the bottleneck, holds expire while riders queue at the gateway, and seats are
resold while money is in flight. PayQueue separates **demand intake** from **checkout**
with two queues:

1. **Waiting room** — everyone who wants the sale, ordered FIFO.
2. **Payment queue** — only as many riders as there are unsold seats (plus the seats they
   hold), each with a time-boxed seat hold.

## 2. Components

```
browser (React SPA)
   │  REST + SSE
   ▼
Go API (single binary)
   ├─ auth (JWT, bcrypt)              ├─ booking service (state machine)
   ├─ HTTP handlers / middleware      ├─ admission controller (promotion loop)
   ├─ SSE hub (Redis pub/sub)         ├─ expiry / refund / reconcile loops
   └─ payment.Gateway ────────────────┴─ sandbox PSP (cmd/mockgw) or Razorpay
        │
        ├── PostgreSQL 18  (authoritative: inventory, bookings, payments, refunds, outbox)
        └── Redis 8        (coordination: waiting ZSET, admitted hash, token INCR, pub/sub)
```

The API, workers and admission controller run in one process for the demo, but every
background loop is idempotent and can be split into separate processes. All shared state
lives in PostgreSQL/Redis, not in memory (only the promotion trigger channel is local and
is backed by a 0.7 s sweep).

## 3. Invariants

| # | Invariant | Enforcement |
|---|-----------|-------------|
| I1 | `held + sold ≤ total_seats` | `SELECT … FOR UPDATE` on `trips`, then insert seats only while the count fits |
| I2 | A seat is live for at most one booking | Partial unique index `booking_seats(seat_id) WHERE released_at IS NULL` |
| I3 | One live booking per user per trip | Partial unique index on `bookings(trip_id,user_id)` for non-terminal states |
| I4 | One payment outcome per order | Unique `payment_transactions(booking_id)` and `(gateway_order_id)`, set-based state transitions |
| I5 | No seat held past its TTL | `expiry` sweeper every second + `hold_expires_at` predicates on every allocation path |
| I6 | Money always converges | Signed webhook is authoritative; dedupe by event id; reconciler; late capture → refund |

Redis is never trusted for capacity. A Redis flush can lose *position hints*, but
`ensureQueue` rebuilds waiting/admitted state from `queue_entries` and live seats.

## 4. Booking state machine

```
QUEUED ── sale opens ──▶ WAITING ── admitted (seat CAS) ──▶ SEAT_HELD
                                                              │
                                              POST /pay       ▼
                                                       PAYMENT_PENDING
                                                          │        │
                                             success ─────┘        └───── failure
                                                │                        │
                                                ▼                        ▼
                                            CONFIRMED                 FAILED
                                                                         │
SEAT_HELD / PAYMENT_PENDING ── TTL ──▶ EXPIRED ◀─────────────────────────┘
WAITING ── last seat sold ──▶ SOLD_OUT
any non-confirmed ── user leaves ──▶ CANCELLED
```

`CONFIRMED`, `FAILED`, `EXPIRED`, `SOLD_OUT`, `CANCELLED` are terminal. Seat ownership is
derived from `booking_seats` rows with `released_at IS NULL`; releasing a booking stamps
`released_at`, so the partial unique index immediately allows reallocation. A confirmed
booking keeps its `SOLD` seat rows.

## 5. Admission (promotion) algorithm

`PromoteTrip(tripID)` runs on a 0.7 s ticker and on a trigger after join/failure/expiry:

```
lock trip row FOR UPDATE
count live seats (held + sold)
while capacity remains:
    head = waiting ZSET min score (Redis); fallback: rebuild from DB
    skip/drop if user has no live WAITING booking
    try to allocate requested seats, else best available seats of the same count
    if allocation succeeds:
        insert booking_seats (unique live-seat index is the final guard)
        booking → SEAT_HELD, hold_expires_at = now + trip TTL
        write queue_entries ADMITTED, admitted hash in Redis
        publish user + trip events
    if the requested count > remaining capacity: break (FIFO head-of-line kept)
if sold == total and held == 0:
    trip → COMPLETE; waiting bookings → SOLD_OUT; purge Redis waiting set
```

The lock serializes all promotions for a trip. The seat CAS (conditional insert guarded
by the partial unique index) is the last line of defence, so even a bug in counting cannot
double-allocate; it can only fail the allocation and leave the rider waiting.

**Multi-seat note:** if a rider asked for 2 specific seats and only 1 is left, promotion
fails cleanly and the rider stays at the head. If their preferred seats were taken but
enough other seats exist, they are allocated the best available ones instead. This
preserves the HLD's capacity invariant without starving the queue.

## 6. Payment convergence

1. `POST /bookings/{id}/pay` verifies the booking is `SEAT_HELD`/`PAYMENT_PENDING`, the
   hold is unexpired, and `Idempotency-Key` equals the key issued at admission.
2. The gateway order is created server-side and persisted **before** it is returned. A
   concurrent second call re-reads the persisted order instead of creating a second one.
3. Booking → `PAYMENT_PENDING`; the browser opens the hosted checkout (sandbox iframe or
   Razorpay Checkout).
4. The gateway sends a signed webhook. The handler:
   verifies the raw-body HMAC → rejects unknown event types → dedupes `event_id` →
   applies the transition in one transaction → acknowledges.
5. `ApplyPaymentSuccess` locks the booking and the trip, re-checks amount/currency and
   state, marks seats `SOLD`, booking `CONFIRMED`, payment `SUCCESS`, writes the
   notification/outbox row. If the booking is already terminal, the result is a no-op.
6. `ApplyPaymentFailure` releases the hold, marks `FAILED`, and triggers promotion.
7. If the booking was `EXPIRED` when the capture arrives, the seat is *not* resurrected:
   the payment is recorded, a `refunds` row is inserted, and the refund worker calls the
   PSP. This is the "money arrived after the hold died" case.
8. The reconciler polls the PSP for orders still `PENDING` after 90 s, so a lost webhook
   cannot strand a paid rider.

Checkout-return signature verification exists for Razorpay's browser callback, but the
webhook remains the source of truth; both paths are idempotent.

## 7. Failure and recovery

| Failure | Behaviour |
|---------|-----------|
| API crashes mid-promotion | Seat inserts and booking state commit atomically; Redis can be rebuilt from PostgreSQL |
| Redis restart/flush | `ensureQueue` rebuilds ZSET/hash from `queue_entries` + live bookings on the next pass |
| Webhook lost | Reconciler polls gateway order status |
| Duplicate webhook | `webhook_events` primary key; second delivery returns `duplicate` |
| Webhook apply error | Dedupe marker is removed so the retry can be processed |
| Payment succeeds after expiry | Recorded + auto-refund, booking stays `EXPIRED` |
| Gateway down on `pay` | `502 GATEWAY_UNAVAILABLE`; seat hold is untouched and the rider can retry |
| Sell-out | Remaining waiters marked `SOLD_OUT`, Redis queue purged, trip `COMPLETE` |
| Process shutdown | `http.Server.Shutdown` with 15 s grace; workers stop via context |

## 8. Data model (PostgreSQL)

- `trips` — inventory counters are **derived** from seats/bookings, but the row is the
  lock for promotions; `status`, `sale_open_at`, `hold_ttl_seconds`.
- `seats` — one row per physical seat, `status` (`AVAILABLE`/`HELD`/`SOLD`) kept in sync
  with live `booking_seats`.
- `bookings` — FSM state, token, requested seats, amount, hold deadline, idempotency key.
- `booking_seats` — live allocation; `released_at` + partial unique index is the
  double-allocation guard.
- `queue_entries` — durable FIFO (`token`, state, timestamps) used to rebuild Redis.
- `payment_transactions` — one row per booking; unique order id; status and last event.
- `webhook_events` — processed gateway event ids (dedupe).
- `refunds` — durable refund queue with attempts and last error.
- `notifications`, `outbox`, `audit_events` — user feed, transactional notifications,
  operational trail.

Migrations are embedded and applied at startup (`schema_migrations`).

## 9. Observability and security

- JSON logs with request id, method, path, status, duration.
- `/metrics` in Prometheus text format: HTTP counts, queue depth/admitted per open trip,
  payment outcomes, promotions, registrations. Optional `METRICS_TOKEN`.
- `/healthz` liveness, `/readyz` checks PostgreSQL + Redis.
- Webhooks: HMAC over the raw body before JSON parsing; constant-time compare; unknown
  gateways 404; body size capped.
- Auth: bcrypt cost 12, JWT HS256 with 24 h TTL, dummy-hash comparison for unknown emails,
  login limiter, role checks for admin routes, `DEV_MODE` gates demo-only endpoints.
- CORS allow-list, security headers, body size limits, request rate limiting.

## 10. Trade-offs

- **SSE instead of WebSocket**: the stream is server→client only; SSE survives proxies,
  needs no upgrade protocol, and is enough for position/ETA/seat updates.
- **Row lock instead of distributed leader election**: one sale is one writer; the lock
  is crash-safe and avoids split-brain. Horizontal scaling would shard by `trip_id`.
- **Async admission**: keeps join latency tiny; the UI shows `WAITING` for up to ~0.7 s.
- **PostgreSQL as queue source of truth**: slightly more work than trusting Redis, but
  meets the HLD's recovery requirement and makes double allocation structurally
  impossible.
- **No email/SMS/Kafka**: notifications are in-app; the outbox publisher is Redis pub/sub.
  A production deployment would add an email worker consuming the outbox table.

## 11. Measured results

- 50 000 users, 1 000 seats, 3 runs: 0 duplicate allocations, 0 oversubscription events,
  100 % sell-through, ~8–9.5 min completion, peak concurrent checkouts = 1 000.
- 35 riders on a 30-seat flash sale: 30 held / 5 waiting; a declined payment immediately
  promotes the first waiter; still 0 duplicate seat rows.
- Hold expiry releases inventory; late capture is refunded automatically.
