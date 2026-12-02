# PayQueue — bus booking with a two-stage payment queue

A full-stack bus-ticket booking system built from `Payment_Queue_Booking_HLD.pdf`.
The design goal is the one in the report: **a flash sale must not melt checkout**.
Instead of letting every rider hit the payment gateway at once, PayQueue puts them in
a FIFO waiting room and admits only as many as there are unsold seats. Admission is a
durable seat hold; the payment queue can never be larger than remaining inventory.

```
join queue ──▶ WAITING ──(FIFO, capacity-gated)──▶ SEAT_HELD ──▶ PAYMENT_PENDING
                                                       │                 │
                                                       │ hold TTL        │ signed webhook
                                                       ▼                 ▼
                                                    EXPIRED           CONFIRMED
                                                       │                 │
                                                       └── promotion ◀───┘  (seat released on failure/expiry)
```

## What is implemented

**Admission control**
- FIFO waiting room per trip (Redis ZSET, durable order in PostgreSQL `queue_entries`).
- Payment queue capacity = unsold seats; capacity is enforced in PostgreSQL with a
  `SELECT … FOR UPDATE` on the trip row plus a conditional seat allocation (CAS).
- One live place per user per trip; duplicate joins return the existing booking.
- Multi-seat bookings (1–4 seats) with best-available substitution when the preferred
  seats were taken while the rider waited.
- Promotion on payment failure, hold expiry, and manual leave; waiting users are purged
  and marked `SOLD_OUT` when the last seat sells.
- Live position, queue depth and ETA over SSE (`/api/v1/trips/{id}/stream`).

**Booking + payment**
- Explicit booking state machine persisted in PostgreSQL:
  `QUEUED → WAITING → SEAT_HELD → PAYMENT_PENDING → CONFIRMED | FAILED | EXPIRED | SOLD_OUT`.
- Server-side gateway order creation with an idempotency key bound to the hold.
- Signed, raw-body-verified webhooks; deliveries deduplicated by gateway event id;
  state transitions are idempotent, so replays and the browser return path converge.
- Reconciliation loop polls the PSP for orders whose webhook never arrived.
- Late capture (money arrives after the hold expired) is detected, acknowledged, and
  auto-refunded by a durable refund queue.
- Ticket with deterministic PNR, seat labels, operator, route and fare.

**Payment gateways**
- **Sandbox PSP** (`cmd/mockgw`): a separate service with authenticated order API, a
  hosted interactive checkout (UPI, card, netbanking, wallet, OTP), signed webhooks with
  retries, refunds, order status, and deterministic scenarios (`success`, `declined`,
  `insufficient`, `timeout`) plus a late-capture trigger. No real keys needed.
- **Razorpay adapter**: Orders API, `HMAC-SHA256(order_id|payment_id, key_secret)`
  checkout verification, `X-Razorpay-Signature` webhook verification with
  `X-Razorpay-Event-Id` dedupe, and refunds. Set `PAYMENT_GATEWAY=razorpay`.

**Product surface**
- Seat map with deck/layout, fare per seat, held/sold states and live updates.
- Trip search by route/date, sale countdown, queue position/ETA, hold countdown.
- Bookings list, booking detail with payment timeline, printable ticket, notifications.
- Admin console: live queue metrics, promotion counts, demo-fill, open sale.
- JWT + bcrypt auth, login rate limiting, request rate limiting, JSON error envelope,
  request IDs, audit events, transactional outbox → Redis pub/sub notifications.

## Stack

| Layer     | Choice |
|-----------|--------|
| Backend   | Go 1.26, `net/http` ServeMux (method patterns), pgx v5, go-redis v9, golang-jwt v5 |
| Database  | PostgreSQL 18 — source of truth, constraints + transactions |
| Cache/coordination | Redis 8 — waiting ZSET, admitted hash, token counter, pub/sub, SSE fan-out |
| Frontend  | React 19, TypeScript 5.9, React Router 7, Vite 8 |
| Payments  | Bundled sandbox PSP + Razorpay adapter behind one `payment.Gateway` interface |

## Quick start (local, no payment keys)

Requirements: Go ≥1.24, Node ≥20.19, PostgreSQL 18 binaries, Redis, `make`.

```bash
cp .env.example .env          # dev defaults are complete
make infra-up                 # starts local Postgres + Redis (data in .dev/)
make install                  # frontend dependencies
make seed                     # migrations + routes, buses, 49 trips, demo users
make build                    # frontend/dist + backend binaries

# terminal 1
make api                      # http://localhost:8080
# terminal 2
make gateway                  # sandbox PSP on http://localhost:8081
```

Open **http://localhost:8080**. The Go server serves `frontend/dist` with SPA fallback.
For frontend hot reload, run `make web` (Vite on :5173, proxies `/api` to :8080).

Docker alternative:

```bash
docker compose up --build     # app on http://localhost:8080
```

### Demo accounts

| Role  | Email | Password |
|-------|-------|----------|
| Rider | `rider@payqueue.dev` | `Rider@12345` |
| Admin | `admin@payqueue.dev` | `Admin@12345` |

Synthetic riders created by **Admin → Demo fill** use `Demo@12345!`.

### 90-second demo script

1. Sign in as the rider, open the **flash sale** trip (Bengaluru → Chennai, 30 seats,
   highlighted on the home page), pick seats, join the sale.
2. The seats are held with a countdown; **Pay now** opens the sandbox checkout in an
   overlay. Pay with UPI `rider@okhdfc` (or card `4242 4242 4242 4242`, OTP `123456`).
3. The signed webhook confirms the booking; the ticket with PNR appears immediately.
4. As admin, run **Demo fill** with 35 riders on that same trip: 30 are admitted and 5
   wait. In another browser, pay as one of the admitted demo riders with UPI
   `fail@okhdfc` — the payment fails, the seat is released, and the first waiter is
   promoted. The admin live counters move in real time.
5. Payment failure/expiry paths are also visible in the admin console logs; a late
   capture on an expired hold triggers an automatic refund (visible on the booking).

## Configuration

Copy `.env.example`; every value has a working development default. The API refuses to
start with an invalid security posture (short `JWT_SECRET`, missing Razorpay keys,
`DEV_MODE=true` in production, mock gateway in production).

Key variables: `DATABASE_URL`, `REDIS_ADDR`, `JWT_SECRET` (≥32 chars), `PAYMENT_GATEWAY`
(`mock`|`razorpay`), `MOCK_GATEWAY_URL`, `MOCK_WEBHOOK_SECRET`, `STATIC_DIR`, `DEV_MODE`,
`RAZORPAY_KEY_ID`/`RAZORPAY_KEY_SECRET`/`RAZORPAY_WEBHOOK_SECRET`, `DEFAULT_HOLD_TTL_SECONDS`,
`MAX_SEATS_PER_BOOKING`, `RATE_LIMIT_PER_MIN`, `METRICS_TOKEN`.

For real Razorpay: set the three `RAZORPAY_*` values, `PAYMENT_GATEWAY=razorpay`, point the
dashboard webhook at `POST /api/v1/webhooks/payments/razorpay`, and build the frontend.
The hosted sandbox gateway is disabled in production.

## API (summary)

| Method | Path | Purpose |
|--------|------|---------|
| POST | `/api/v1/auth/register`, `/login` | Session (JWT) |
| GET | `/api/v1/trips?from=&to=&date=&status=` | Search inventory |
| GET | `/api/v1/trips/{id}` | Trip + seat map + gateway |
| GET | `/api/v1/trips/{id}/seats` | Authenticated seat map |
| POST | `/api/v1/trips/{id}/queue/join` | Join sale (`seat_ids`, `seat_count`) |
| GET | `/api/v1/trips/{id}/queue/me` | Position, ETA, hold, idempotency key |
| DELETE | `/api/v1/trips/{id}/queue` | Leave sale |
| GET | `/api/v1/trips/{id}/stream` | SSE queue/trip updates |
| POST | `/api/v1/bookings/{id}/pay` | Create/reuse order (`Idempotency-Key` header) |
| POST | `/api/v1/bookings/{id}/verify-payment` | Razorpay checkout return verification |
| GET | `/api/v1/bookings`, `/bookings/{id}`, `/bookings/{id}/ticket` | Bookings + ticket |
| POST | `/api/v1/webhooks/payments/{gateway}` | Signed payment webhooks |
| POST | `/api/v1/admin/trips/{id}/open` · `/demo-fill` | Sale controls (admin/dev) |
| GET | `/api/v1/admin/metrics`, `/admin/trips/{id}/metrics` | Live operations |
| GET | `/healthz`, `/readyz`, `/metrics` | Liveness, readiness, Prometheus text |

## Verification

```bash
make test     # go vet + unit tests, frontend typecheck
make sim      # dual-queue simulation (HLD evaluation method)
```

Verified locally end-to-end through the real HTTP surface and the sandbox PSP:

- Join → hold → order → hosted checkout → signed webhook → `CONFIRMED` ticket
  (`PQ44244249`, 2 seats, ₹3098.00), trip counters `sold=2, held=0, available=28`.
- Duplicate webhook delivery: first `processed`, second `duplicate`; forged signature → `401`.
- Paying an already-confirmed booking → `409 ALREADY_PAID`.
- 30-seat flash sale with 35 riders: 30 `SEAT_HELD`, 5 `WAITING`, 0 duplicate seat rows.
  A declined UPI payment releases the seat and the first waiter becomes `SEAT_HELD`,
  still 30 admitted / 4 waiting, 0 duplicate allocations.
- Forced hold expiry: booking becomes `EXPIRED`, seat returns to inventory; a late
  capture then applies the payment but keeps the booking `EXPIRED` and processes an
  automatic refund (`PROCESSED`).
- Simulator, 3 runs × 1 000 seats × 50 000 users: **duplicate allocations = 0,
  oversubscription events = 0**, 100 % sell-through.
- `go vet ./...`, `go test ./...` and `npm run build` pass.

## Design decisions and limits

- **PostgreSQL is authoritative; Redis is coordination.** Losing Redis cannot lose a
  booking: queues rebuild from `bookings` + `queue_entries`, and duplicate allocation is
  impossible because seats are unique live rows. Redis pub/sub is best-effort (SSE also
  polls once per second).
- **Single logical writer per trip** is a `FOR UPDATE` lock on the trip row rather than
  leader election. This is simple, crash-safe, and enough for the write rate of one sale.
- **Promotion is asynchronous** (~0.7 s loop plus immediate trigger), so a join response
  can briefly say `WAITING`; the client follows SSE/polling. This keeps joins fast.
- **Notifications** use a transactional outbox → Redis pub/sub and a notifications table,
  not email/SMS. No Kafka/email/provider dependencies are included.
- The sandbox PSP keeps orders in memory; it is a demo service, not durable infrastructure.
- Refunds are automatic but retried by the durable `refunds` table; no manual finance UI.
- Frontend is a single-page app served by Go; no SSR, no external auth provider.
