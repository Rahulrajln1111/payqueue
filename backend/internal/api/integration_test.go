package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/payqueue/busqueue/internal/auth"
	"github.com/payqueue/busqueue/internal/booking"
	"github.com/payqueue/busqueue/internal/config"
	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/metrics"
	"github.com/payqueue/busqueue/internal/payment"
	"github.com/payqueue/busqueue/internal/queue"
	"github.com/payqueue/busqueue/internal/store"
)

type fakePSP struct {
	mu      sync.Mutex
	seq     int
	orders  map[string]*fakeOrder
	refunds map[string]int64
}

type fakeOrder struct {
	ID        string
	Amount    int64
	Status    string
	PaymentID string
}

func newFakePSP(t *testing.T) (*fakePSP, *httptest.Server) {
	t.Helper()
	psp := &fakePSP{
		orders:  map[string]*fakeOrder{},
		refunds: map[string]int64{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/orders", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Amount   int64  `json:"amount"`
			Currency string `json:"currency"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		psp.mu.Lock()
		psp.seq++
		id := fmt.Sprintf("order_test_%d", psp.seq)
		psp.orders[id] = &fakeOrder{ID: id, Amount: req.Amount, Status: "created"}
		psp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "amount": req.Amount, "currency": "INR", "status": "created",
		})
	})
	mux.HandleFunc("GET /api/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		psp.mu.Lock()
		o, ok := psp.orders[r.PathValue("id")]
		var copyOrder fakeOrder
		if ok {
			copyOrder = *o
		}
		psp.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": copyOrder.Status, "payment_id": copyOrder.PaymentID, "amount": copyOrder.Amount,
		})
	})
	mux.HandleFunc("POST /api/refunds", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PaymentID string `json:"payment_id"`
			Amount    int64  `json:"amount"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		psp.mu.Lock()
		psp.refunds[req.PaymentID] = req.Amount
		psp.seq++
		rfndID := fmt.Sprintf("rfnd_test_%d", psp.seq)
		psp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"id": rfndID, "status": "processed"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return psp, srv
}

type testEnv struct {
	cfg     config.Config
	store   *store.Store
	q       *queue.Manager
	rdb     *redis.Client
	svc     *booking.Service
	authMgr *auth.Manager
	pwHash  string
	reg     *metrics.Registry
	httpSrv *httptest.Server
	psp     *fakePSP
}

func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	baseDSN := os.Getenv("DATABASE_URL")
	if baseDSN == "" {
		baseDSN = "postgres://busqueue:busqueue@localhost:5432/busqueue?sslmode=disable"
	}
	testDSN := ensureTestDatabase(t, baseDSN)

	redisAddr := os.Getenv("REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = "localhost:6379"
	}
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, DB: 15})
	pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		_ = rdb.Close()
		t.Skipf("redis unavailable: %v", err)
	}
	if err := rdb.FlushDB(pingCtx).Err(); err != nil {
		_ = rdb.Close()
		t.Fatalf("flush redis: %v", err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(context.Background(), testDSN, log)
	if err != nil {
		_ = rdb.Close()
		t.Skipf("postgres unavailable: %v", err)
	}
	// Reset schema on the dedicated test database so every test starts clean.
	if _, err := st.Pool.Exec(context.Background(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		st.Close()
		_ = rdb.Close()
		t.Fatalf("reset test schema: %v", err)
	}
	st.Close()

	st, err = store.Open(context.Background(), testDSN, log)
	if err != nil {
		_ = rdb.Close()
		t.Fatalf("reopen migrated test store: %v", err)
	}

	psp, pspSrv := newFakePSP(t)
	cfg := config.Config{
		Env:                  "development",
		HTTPAddr:             ":0",
		DatabaseURL:          testDSN,
		RedisAddr:            redisAddr,
		RedisDB:              15,
		JWTSecret:            "test-jwt-secret-0123456789abcdef0123456789",
		JWTTTL:               time.Hour,
		HoldTTL:              120 * time.Second,
		MaxSeatsPerUser:      6,
		PaymentGateway:       "mock",
		AllowedOrigins:       []string{"http://localhost:5173"},
		MockGatewayURL:       pspSrv.URL,
		MockGatewayPublicURL: "http://localhost:8081",
		MockGatewayKeyID:     "key",
		MockGatewayKeySecret: "secret",
		MockWebhookSecret:    "whsec_integration_test_secret_1234",
		DevMode:              true,
		RateLimitPerMin:      5000,
	}

	gw := payment.NewMockGateway(cfg.MockGatewayURL, cfg.MockGatewayKeyID, cfg.MockGatewayKeySecret, cfg.MockWebhookSecret)
	gw.PublicURL = cfg.MockGatewayPublicURL
	q := queue.New(rdb)
	authMgr := auth.NewManager(cfg.JWTSecret, cfg.JWTTTL)
	pwHash, _ := authMgr.HashPassword("Secret@12345")
	reg := metrics.New()
	svc := booking.NewService(st, q, gw, cfg, log)
	svc.SetMetrics(reg)
	apiSrv := NewServer(cfg, st, q, svc, authMgr, log, reg)
	httpSrv := httptest.NewServer(apiSrv.Handler())

	t.Cleanup(func() {
		httpSrv.Close()
		_ = rdb.FlushDB(context.Background())
		_ = rdb.Close()
		st.Close()
	})

	return &testEnv{
		cfg: cfg, store: st, q: q, rdb: rdb, svc: svc,
		authMgr: authMgr, pwHash: pwHash, reg: reg, httpSrv: httpSrv, psp: psp,
	}
}

func ensureTestDatabase(t *testing.T, dsn string) string {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Skipf("parse dsn: %v", err)
	}
	adminURL := *parsed
	adminURL.Path = "/postgres"

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, adminURL.String())
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	defer conn.Close(ctx)

	var exists bool
	_ = conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'busqueue_test')`).Scan(&exists)
	if !exists {
		if _, err := conn.Exec(ctx, `CREATE DATABASE busqueue_test`); err != nil {
			t.Skipf("cannot create busqueue_test database: %v", err)
		}
	}
	testURL := *parsed
	testURL.Path = "/busqueue_test"
	return testURL.String()
}

func (e *testEnv) createTripWithSeats(t *testing.T, seatCount int, holdTTL int, maxPerUser int) *domain.Trip {
	t.Helper()
	ctx := context.Background()
	var opID, busID, routeID string
	if err := e.store.Pool.QueryRow(ctx, `
		INSERT INTO operators (name, code) VALUES ('Test Operator', $1)
		ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name RETURNING id`,
		fmt.Sprintf("OP_%d", time.Now().UnixNano())).Scan(&opID); err != nil {
		t.Fatalf("insert operator: %v", err)
	}
	if err := e.store.Pool.QueryRow(ctx, `
		INSERT INTO buses (operator_id, name, bus_type, total_seats)
		VALUES ($1, 'Test Sleeper', 'AC_SLEEPER', $2) RETURNING id`, opID, seatCount).Scan(&busID); err != nil {
		t.Fatalf("insert bus: %v", err)
	}
	if err := e.store.Pool.QueryRow(ctx, `
		INSERT INTO routes (origin_city, destination_city, distance_km, duration_minutes)
		VALUES ($1, 'Chennai', 350, 360) RETURNING id`,
		fmt.Sprintf("Bengaluru-%d", time.Now().UnixNano())).Scan(&routeID); err != nil {
		t.Fatalf("insert route: %v", err)
	}
	specs := make([]store.SeatSpec, seatCount)
	for i := range seatCount {
		specs[i] = store.SeatSpec{
			Label: fmt.Sprintf("L%02d", i+1), Deck: "LOWER",
			Row: i/3 + 1, Col: i % 3, SeatType: "SLEEPER", FarePaise: 100_00,
		}
	}
	dep := time.Now().Add(6 * time.Hour)
	trip, err := e.store.CreateTrip(ctx, store.CreateTripInput{
		RouteID: routeID, BusID: busID, DepartureAt: dep, ArrivalAt: dep.Add(5 * time.Hour),
		SaleOpenAt: time.Now().Add(-time.Minute), BaseFarePaise: 100_00,
		HoldTTLSeconds: holdTTL, MaxSeatsPerUser: maxPerUser, Seats: specs,
	})
	if err != nil {
		t.Fatalf("create trip: %v", err)
	}
	if _, err := e.store.SetTripStatus(ctx, trip.ID, domain.TripScheduled, domain.TripOpen); err != nil {
		t.Fatalf("open trip: %v", err)
	}
	return trip
}

func (e *testEnv) registerUser(t *testing.T, email string, role domain.Role) (*domain.User, string) {
	t.Helper()
	u, err := e.store.CreateUser(context.Background(), store.CreateUserInput{
		Email: email, PasswordHash: e.pwHash, FullName: "Rider " + email,
		Role: role, MaxSeatsPerBooking: 6,
	})
	if err != nil {
		t.Fatalf("create user %s: %v", email, err)
	}
	tok, _, err := e.authMgr.Issue(u.ID, string(u.Role))
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return u, tok
}

func (e *testEnv) doJSON(t *testing.T, method, path, token string, body any, headers map[string]string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.httpSrv.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, respBytes
}

func (e *testEnv) sendWebhook(t *testing.T, eventID, eventType, orderID, paymentID string, amount int64, secret string) (int, []byte) {
	t.Helper()
	payload := map[string]any{
		"id":   eventID,
		"type": eventType,
		"data": map[string]any{
			"order_id":          orderID,
			"payment_id":        paymentID,
			"amount":            amount,
			"currency":          "INR",
			"error_description": "simulated decline",
		},
	}
	raw, _ := json.Marshal(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	sig := hex.EncodeToString(mac.Sum(nil))

	req, _ := http.NewRequest(http.MethodPost, e.httpSrv.URL+"/api/v1/webhooks/payments/mock", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Payqueue-Signature", sig)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("send webhook: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestFlashSaleConcurrencyPromotionSellOutAndOutbox(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	trip := env.createTripWithSeats(t, 6, 120, 2)

	const totalRiders = 25
	type rider struct {
		user  *domain.User
		token string
	}
	riders := make([]rider, totalRiders)
	for i := range totalRiders {
		u, tok := env.registerUser(t, fmt.Sprintf("r%02d@test.dev", i+1), domain.RoleUser)
		riders[i] = rider{user: u, token: tok}
	}

	// 25 riders hit POST /queue/join concurrently.
	var wg sync.WaitGroup
	for i := range totalRiders {
		wg.Add(1)
		go func(r rider) {
			defer wg.Done()
			code, body := env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", r.token,
				map[string]any{"seat_count": 1}, nil)
			if code != http.StatusOK {
				t.Errorf("join failed (%d): %s", code, string(body))
			}
		}(riders[i])
	}
	wg.Wait()

	if err := env.svc.PromoteTrip(ctx, trip.ID); err != nil {
		t.Fatalf("promote trip: %v", err)
	}

	// Verify Invariants I1, I2, I3: 6 held, 19 waiting, 0 duplicate live seats.
	admittedCount, _ := env.q.AdmittedCount(ctx, trip.ID)
	waitingCount, _ := env.q.WaitingSize(ctx, trip.ID)
	if admittedCount != 6 || waitingCount != 19 {
		t.Fatalf("expected admitted=6 waiting=19, got admitted=%d waiting=%d", admittedCount, waitingCount)
	}

	// Find the 6 admitted bookings and verify tokens 1..6 won in strict FIFO order.
	rows, err := env.store.Pool.Query(ctx, `
		SELECT id, user_id, queue_token, idempotency_key, amount_paise
		FROM bookings WHERE trip_id = $1 AND state = 'SEAT_HELD'
		ORDER BY queue_token ASC`, trip.ID)
	if err != nil {
		t.Fatalf("query held bookings: %v", err)
	}
	type heldInfo struct {
		id, userID, idem string
		token, amount    int64
	}
	var held []heldInfo
	for rows.Next() {
		var h heldInfo
		if err := rows.Scan(&h.id, &h.userID, &h.token, &h.idem, &h.amount); err != nil {
			t.Fatalf("scan held: %v", err)
		}
		held = append(held, h)
	}
	rows.Close()
	if len(held) != 6 || held[0].token != 1 || held[5].token != 6 {
		t.Fatalf("FIFO violated on initial admission: %+v", held)
	}

	tokenByUser := map[string]string{}
	for _, r := range riders {
		tokenByUser[r.user.ID] = r.token
	}

	// Rider with queue_token=1 starts payment and gets declined via webhook.
	first := held[0]
	code, payBody := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+first.id+"/pay",
		tokenByUser[first.userID], nil, map[string]string{"Idempotency-Key": first.idem})
	if code != http.StatusOK {
		t.Fatalf("start payment failed (%d): %s", code, string(payBody))
	}
	var session booking.CheckoutSession
	_ = json.Unmarshal(payBody, &session)
	if !strings.HasPrefix(session.Checkout.CheckoutURL, "http://localhost:8081/checkout") {
		t.Fatalf("expected public checkout URL, got %q", session.Checkout.CheckoutURL)
	}

	// Forged webhook signature must return 401.
	badCode, _ := env.sendWebhook(t, "evt_forged", "payment.failed", session.Payment.GatewayOrderID, "pay_bad", first.amount, "wrong_secret_value_12345")
	if badCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad webhook signature, got %d", badCode)
	}

	// Valid failure webhook releases seat AND removes Redis admitted slot.
	failCode, _ := env.sendWebhook(t, "evt_fail_1", "payment.failed", session.Payment.GatewayOrderID, "pay_fail_1", first.amount, env.cfg.MockWebhookSecret)
	if failCode != http.StatusOK {
		t.Fatalf("expected 200 on failure webhook, got %d", failCode)
	}
	if admittedAfterFail, _ := env.q.AdmittedCount(ctx, trip.ID); admittedAfterFail != 5 {
		t.Fatalf("expected admitted=5 immediately after failure (before promotion), got %d", admittedAfterFail)
	}

	// Promote next waiter (queue_token=7) into the released seat.
	if err := env.svc.PromoteTrip(ctx, trip.ID); err != nil {
		t.Fatalf("promote after failure: %v", err)
	}
	admittedAfterPromo, _ := env.q.AdmittedCount(ctx, trip.ID)
	waitingAfterPromo, _ := env.q.WaitingSize(ctx, trip.ID)
	if admittedAfterPromo != 6 || waitingAfterPromo != 18 {
		t.Fatalf("expected admitted=6 waiting=18 after promotion, got admitted=%d waiting=%d", admittedAfterPromo, waitingAfterPromo)
	}

	// Verify TripMetrics.Promotions == 1!
	tm, err := env.svc.AdminSnapshot(ctx, trip.ID)
	if err != nil {
		t.Fatalf("admin snapshot: %v", err)
	}
	if tm.Promotions != 1 {
		t.Fatalf("expected promotions=1 in TripMetrics, got %d", tm.Promotions)
	}

	// Pay for all 6 currently held bookings and verify sell-out purges the remaining 18 waiters.
	rows, _ = env.store.Pool.Query(ctx, `
		SELECT id, user_id, idempotency_key, amount_paise
		FROM bookings WHERE trip_id = $1 AND state IN ('SEAT_HELD', 'PAYMENT_PENDING')
		ORDER BY queue_token ASC`, trip.ID)
	var active []heldInfo
	for rows.Next() {
		var h heldInfo
		_ = rows.Scan(&h.id, &h.userID, &h.idem, &h.amount)
		active = append(active, h)
	}
	rows.Close()
	if len(active) != 6 {
		t.Fatalf("expected 6 active holds, got %d", len(active))
	}

	for idx, h := range active {
		c, body := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+h.id+"/pay",
			tokenByUser[h.userID], nil, map[string]string{"Idempotency-Key": h.idem})
		if c != http.StatusOK {
			t.Fatalf("pay %d failed (%d): %s", idx, c, string(body))
		}
		var sess booking.CheckoutSession
		_ = json.Unmarshal(body, &sess)
		evID := fmt.Sprintf("evt_ok_%d", idx+1)
		payID := fmt.Sprintf("pay_ok_%d", idx+1)
		wc, wbody := env.sendWebhook(t, evID, "payment.captured", sess.Payment.GatewayOrderID, payID, h.amount, env.cfg.MockWebhookSecret)
		if wc != http.StatusOK || !strings.Contains(string(wbody), `"processed"`) {
			t.Fatalf("webhook %d failed (%d): %s", idx, wc, string(wbody))
		}
		// Replay same webhook event ID -> duplicate.
		dupCode, dupBody := env.sendWebhook(t, evID, "payment.captured", sess.Payment.GatewayOrderID, payID, h.amount, env.cfg.MockWebhookSecret)
		if dupCode != http.StatusOK || !strings.Contains(string(dupBody), `"duplicate"`) {
			t.Fatalf("expected duplicate webhook response, got %d: %s", dupCode, string(dupBody))
		}
	}

	// Paying an already-confirmed booking returns 409 ALREADY_PAID.
	paidCode, paidBody := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+active[0].id+"/pay",
		tokenByUser[active[0].userID], nil, map[string]string{"Idempotency-Key": active[0].idem})
	if paidCode != http.StatusConflict || !strings.Contains(string(paidBody), "ALREADY_PAID") {
		t.Fatalf("expected 409 ALREADY_PAID, got %d: %s", paidCode, string(paidBody))
	}

	// Ticket endpoint returns deterministic PNR.
	tCode, tBody := env.doJSON(t, http.MethodGet, "/api/v1/bookings/"+active[0].id+"/ticket",
		tokenByUser[active[0].userID], nil, nil)
	if tCode != http.StatusOK || !strings.Contains(string(tBody), `"PQ`) {
		t.Fatalf("expected confirmed ticket with PNR, got %d: %s", tCode, string(tBody))
	}

	// Verify sell-out invariants (I5): trip COMPLETE, 6 sold, 0 waiting, 0 admitted, 18 SOLD_OUT, 0 duplicate seats.
	updatedTrip, _ := env.store.GetTrip(ctx, trip.ID)
	if updatedTrip.Status != domain.TripComplete || updatedTrip.SoldSeats != 6 || updatedTrip.HeldSeats != 0 || updatedTrip.AvailableSeats != 0 {
		t.Fatalf("unexpected completed trip state: %+v", updatedTrip)
	}
	finalAdmitted, _ := env.q.AdmittedCount(ctx, trip.ID)
	finalWaiting, _ := env.q.WaitingSize(ctx, trip.ID)
	if finalAdmitted != 0 || finalWaiting != 0 {
		t.Fatalf("expected empty Redis queues after sell-out, got admitted=%d waiting=%d", finalAdmitted, finalWaiting)
	}
	var soldOutUsers int
	_ = env.store.Pool.QueryRow(ctx, `SELECT count(*) FROM bookings WHERE trip_id = $1 AND state = 'SOLD_OUT'`, trip.ID).Scan(&soldOutUsers)
	if soldOutUsers != 18 {
		t.Fatalf("expected 18 purged SOLD_OUT bookings, got %d", soldOutUsers)
	}
	var dupSeats int
	_ = env.store.Pool.QueryRow(ctx, `
		SELECT count(*) FROM (
			SELECT seat_id FROM booking_seats WHERE trip_id = $1 AND released_at IS NULL
			GROUP BY seat_id HAVING count(*) > 1
		) d`, trip.ID).Scan(&dupSeats)
	if dupSeats != 0 {
		t.Fatalf("INVARIANT VIOLATION: %d duplicate seat allocations", dupSeats)
	}

	// Drain transactional outbox and verify backlog == 0.
	env.svc.DrainOutboxOnce(ctx)
	backlog, err := env.store.OutboxBacklog(ctx)
	if err != nil || backlog != 0 {
		t.Fatalf("expected outbox backlog 0 after drain, got %d (err=%v)", backlog, err)
	}
}

func TestMultiSeatHeadOfLineAndInsufficientInventory(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	trip := env.createTripWithSeats(t, 4, 120, 4)

	_, tokA := env.registerUser(t, "a@test.dev", domain.RoleUser)
	uB, tokB := env.registerUser(t, "b@test.dev", domain.RoleUser)
	uC, tokC := env.registerUser(t, "c@test.dev", domain.RoleUser)

	// A asks for 3 seats -> admitted (3 held, 1 available).
	env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", tokA, map[string]any{"seat_count": 3}, nil)
	_ = env.svc.PromoteTrip(ctx, trip.ID)

	// B asks for 2 seats, C asks for 1 seat.
	env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", tokB, map[string]any{"seat_count": 2}, nil)
	env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", tokC, map[string]any{"seat_count": 1}, nil)
	_ = env.svc.PromoteTrip(ctx, trip.ID)

	// Because 4 unsold seats still exist (3 are merely HELD), B MUST NOT be downgraded to 1 seat
	// and FIFO head-of-line must keep both B and C WAITING.
	bBooking, _ := env.store.ActiveBookingForUser(ctx, trip.ID, uB.ID)
	cBooking, _ := env.store.ActiveBookingForUser(ctx, trip.ID, uC.ID)
	if bBooking.State != domain.BookingWaiting || bBooking.SeatCount != 2 {
		t.Fatalf("expected B to stay WAITING for 2 seats, got state=%s count=%d", bBooking.State, bBooking.SeatCount)
	}
	if cBooking.State != domain.BookingWaiting {
		t.Fatalf("expected C to stay behind B in FIFO order, got %s", cBooking.State)
	}

	// Now A pays for their 3 seats -> only 1 unsold seat remains permanently!
	var aID, aIdem string
	var aAmt int64
	_ = env.store.Pool.QueryRow(ctx, `SELECT id, idempotency_key, amount_paise FROM bookings WHERE trip_id = $1 AND state = 'SEAT_HELD'`, trip.ID).
		Scan(&aID, &aIdem, &aAmt)
	_, payRaw := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+aID+"/pay", tokA, nil, map[string]string{"Idempotency-Key": aIdem})
	var sess booking.CheckoutSession
	_ = json.Unmarshal(payRaw, &sess)
	env.sendWebhook(t, "evt_a_paid", "payment.captured", sess.Payment.GatewayOrderID, "pay_a", aAmt, env.cfg.MockWebhookSecret)

	// Next promotion pass: B's 2-seat request can never be satisfied (unsold=1), so B becomes SOLD_OUT
	// and C (1 seat) is promoted into the last seat!
	_ = env.svc.PromoteTrip(ctx, trip.ID)
	bAfter, _ := env.store.GetBooking(ctx, bBooking.ID)
	cAfter, _ := env.store.GetBooking(ctx, cBooking.ID)
	if bAfter.State != domain.BookingSoldOut || bAfter.FailureCode != "insufficient_inventory" {
		t.Fatalf("expected B marked SOLD_OUT/insufficient_inventory, got state=%s code=%s", bAfter.State, bAfter.FailureCode)
	}
	if cAfter.State != domain.BookingSeatHeld || cAfter.SeatCount != 1 {
		t.Fatalf("expected C promoted to SEAT_HELD for last seat, got state=%s count=%d", cAfter.State, cAfter.SeatCount)
	}
}

func TestHoldExpiryLateCaptureAutoRefundAndIsolation(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	trip := env.createTripWithSeats(t, 2, 30, 2)

	u1, tok1 := env.registerUser(t, "late@test.dev", domain.RoleUser)
	_, tok2 := env.registerUser(t, "other@test.dev", domain.RoleUser)

	env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", tok1, map[string]any{"seat_count": 1}, nil)
	env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", tok2, map[string]any{"seat_count": 1}, nil)
	_ = env.svc.PromoteTrip(ctx, trip.ID)

	b1, _ := env.store.ActiveBookingForUser(ctx, trip.ID, u1.ID)
	_, payRaw := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+b1.ID+"/pay", tok1, nil, map[string]string{"Idempotency-Key": b1.IdempotencyKey})
	var sess1 booking.CheckoutSession
	_ = json.Unmarshal(payRaw, &sess1)

	// User 2 also creates an unpaid order (GatewayPaymentID == "") to test refund isolation.
	var b2ID, b2Idem string
	_ = env.store.Pool.QueryRow(ctx, `SELECT id, idempotency_key FROM bookings WHERE trip_id = $1 AND id <> $2`, trip.ID, b1.ID).Scan(&b2ID, &b2Idem)
	env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+b2ID+"/pay", tok2, nil, map[string]string{"Idempotency-Key": b2Idem})

	// Force b1 hold expiry and release it.
	_, _ = env.store.Pool.Exec(ctx, `UPDATE bookings SET hold_expires_at = now() - interval '5 seconds' WHERE id = $1`, b1.ID)
	expiredIDs, err := env.store.ExpiredHoldIDs(ctx, 10)
	if err != nil || len(expiredIDs) != 1 || expiredIDs[0] != b1.ID {
		t.Fatalf("expected b1 in ExpiredHoldIDs, got %v (err=%v)", expiredIDs, err)
	}
	_, _ = env.store.ReleaseBooking(ctx, store.ReleaseInput{
		BookingID: b1.ID, NewState: domain.BookingExpired, Code: "hold_expired", Reason: "expired",
	})
	_ = env.q.RemoveAdmitted(ctx, trip.ID, u1.ID)

	// Late capture webhook arrives AFTER hold expired!
	wCode, _ := env.sendWebhook(t, "evt_late_1", "payment.captured", sess1.Payment.GatewayOrderID, "pay_late_1", b1.AmountPaise, env.cfg.MockWebhookSecret)
	if wCode != http.StatusOK {
		t.Fatalf("expected 200 on late capture webhook, got %d", wCode)
	}

	// Booking must remain EXPIRED (never resurrect seat!), refund queued then processed -> payment REFUNDED.
	env.svc.ProcessRefundsOnce(ctx)

	code1, viewRaw1 := env.doJSON(t, http.MethodGet, "/api/v1/bookings/"+b1.ID, tok1, nil, nil)
	if code1 != http.StatusOK {
		t.Fatalf("get booking 1 failed: %d", code1)
	}
	var view1 bookingView
	_ = json.Unmarshal(viewRaw1, &view1)
	if view1.Booking.State != domain.BookingExpired {
		t.Fatalf("expected late-captured booking to remain EXPIRED, got %s", view1.Booking.State)
	}
	if view1.Refund == nil || view1.Refund.Status != "PROCESSED" {
		t.Fatalf("expected PROCESSED refund on b1, got %+v", view1.Refund)
	}
	if view1.Payment == nil || view1.Payment.Status != domain.PaymentRefunded {
		t.Fatalf("expected payment status REFUNDED after refund processed, got %+v", view1.Payment)
	}

	// Verify b2 (unpaid order with empty payment_id) does NOT leak b1's or any empty-payment_id refund.
	_, viewRaw2 := env.doJSON(t, http.MethodGet, "/api/v1/bookings/"+b2ID, tok2, nil, nil)
	var view2 bookingView
	_ = json.Unmarshal(viewRaw2, &view2)
	if view2.Refund != nil {
		t.Fatalf("unexpected cross-booking refund leak on b2: %+v", view2.Refund)
	}
}

func TestReconcilerRedisRecoverySecurityAndMetrics(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	trip1 := env.createTripWithSeats(t, 4, 120, 2)
	trip2 := env.createTripWithSeats(t, 4, 120, 2)

	u1, tok1 := env.registerUser(t, "rec1@test.dev", domain.RoleUser)
	u2, tok2 := env.registerUser(t, "rec2@test.dev", domain.RoleUser)
	_, adminTok := env.registerUser(t, "admin@test.dev", domain.RoleAdmin)

	// Join both riders on trip1; flush Redis and verify ensureQueue restores everything.
	env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip1.ID+"/queue/join", tok1, map[string]any{"seat_count": 2}, nil)
	env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip1.ID+"/queue/join", tok2, map[string]any{"seat_count": 2}, nil)
	_ = env.svc.PromoteTrip(ctx, trip1.ID)

	if err := env.rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("flush redis: %v", err)
	}
	if err := env.svc.PromoteTrip(ctx, trip1.ID); err != nil {
		t.Fatalf("promote after redis flush: %v", err)
	}
	if admitted, _ := env.q.AdmittedCount(ctx, trip1.ID); admitted != 2 {
		t.Fatalf("expected 2 admitted slots restored from Postgres after Redis flush, got %d", admitted)
	}

	// Simulate lost webhook on u1's order and verify ReconcileOnce confirms the booking!
	b1, _ := env.store.ActiveBookingForUser(ctx, trip1.ID, u1.ID)
	_, payRaw := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+b1.ID+"/pay", tok1, nil, map[string]string{"Idempotency-Key": b1.IdempotencyKey})
	var sess booking.CheckoutSession
	_ = json.Unmarshal(payRaw, &sess)

	env.psp.mu.Lock()
	env.psp.orders[sess.Payment.GatewayOrderID].Status = "captured"
	env.psp.orders[sess.Payment.GatewayOrderID].PaymentID = "pay_reconciled_1"
	env.psp.mu.Unlock()

	_, _ = env.store.Pool.Exec(ctx, `UPDATE payment_transactions SET updated_at = now() - interval '3 minutes' WHERE gateway_order_id = $1`, sess.Payment.GatewayOrderID)
	env.svc.ReconcileOnce(ctx, 90*time.Second)

	b1After, _ := env.store.GetBooking(ctx, b1.ID)
	if b1After.State != domain.BookingConfirmed {
		t.Fatalf("expected reconciler to confirm booking when webhook was lost, got %s", b1After.State)
	}
	_ = u2

	// Security & input validation checks:
	// 1. Non-UUID path params must return 404 (never 500).
	for _, path := range []string{
		"/api/v1/trips/not-a-uuid",
		"/api/v1/trips/not-a-uuid/seats",
		"/api/v1/trips/not-a-uuid/queue/me",
		"/api/v1/bookings/not-a-uuid",
		"/api/v1/bookings/not-a-uuid/ticket",
	} {
		code, _ := env.doJSON(t, http.MethodGet, path, tok1, nil, nil)
		if code != http.StatusNotFound {
			t.Fatalf("expected 404 for malformed UUID on %s, got %d", path, code)
		}
	}

	// 2. access_token query param MUST be rejected on REST endpoints, accepted ONLY on SSE /stream.
	qCode, _ := env.doJSON(t, http.MethodGet, "/api/v1/auth/me?access_token="+tok1, "", nil, nil)
	if qCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when passing access_token in query on REST endpoint, got %d", qCode)
	}
	sseCtx, cancelSSE := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancelSSE()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet,
		env.httpSrv.URL+"/api/v1/trips/"+trip2.ID+"/stream?access_token="+tok1, nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil && !strings.Contains(err.Error(), "context deadline") {
		t.Fatalf("sse connect: %v", err)
	}
	if sseResp != nil {
		if sseResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on SSE stream with access_token, got %d", sseResp.StatusCode)
		}
		sseResp.Body.Close()
	}

	// 3. RBAC: rider gets 403 on admin endpoints; admin gets 200.
	if c, _ := env.doJSON(t, http.MethodGet, "/api/v1/admin/metrics", tok1, nil, nil); c != http.StatusForbidden {
		t.Fatalf("expected 403 for rider on /admin/metrics, got %d", c)
	}
	if c, _ := env.doJSON(t, http.MethodGet, "/api/v1/admin/metrics", adminTok, nil, nil); c != http.StatusOK {
		t.Fatalf("expected 200 for admin on /admin/metrics, got %d", c)
	}

	// 4. Prometheus /metrics with 2 open trips must not interleave metric families.
	mCode, mRaw := env.doJSON(t, http.MethodGet, "/metrics", "", nil, nil)
	if mCode != http.StatusOK {
		t.Fatalf("expected 200 on /metrics, got %d", mCode)
	}
	mText := string(mRaw)
	wTypeIdx := strings.Index(mText, "# TYPE pq_queue_waiting gauge")
	aTypeIdx := strings.Index(mText, "# TYPE pq_queue_admitted gauge")
	lastWaitingIdx := strings.LastIndex(mText, "pq_queue_waiting{")
	if wTypeIdx < 0 || aTypeIdx < 0 || lastWaitingIdx > aTypeIdx {
		t.Fatalf("invalid or interleaved Prometheus queue metric families:\n%s", mText)
	}
}


func TestSixSeatsRepeatBookingAndPostSaleCancellationRefund(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	trip := env.createTripWithSeats(t, 8, 120, 6)

	u1, tok1 := env.registerUser(t, "family@test.dev", domain.RoleUser)
	_, tok2 := env.registerUser(t, "waiter@test.dev", domain.RoleUser)

	// 1. Rider 1 books 6 seats at once with passenger details & boarding/dropping points.
	jCode, jRaw := env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", tok1, map[string]any{
		"seat_count":     6,
		"boarding_point": "Kempegowda Bus Stand (Majestic)",
		"dropping_point": "Koyambedu CMBT",
		"passengers": []map[string]any{
			{"name": "Rahul Razz", "age": 22, "gender": "M"},
			{"name": "Om Anand", "age": 22, "gender": "M"},
		},
	}, nil)
	if jCode != http.StatusOK {
		t.Fatalf("6-seat join failed (%d): %s", jCode, string(jRaw))
	}
	var joinResp struct {
		Queue booking.QueueStatus `json:"queue"`
	}
	_ = json.Unmarshal(jRaw, &joinResp)
	if joinResp.Queue.SeatCount != 6 || joinResp.Queue.AmountPaise != 600_00 {
		t.Fatalf("expected upfront 6-seat fare 60000 while WAITING, got seats=%d amount=%d",
			joinResp.Queue.SeatCount, joinResp.Queue.AmountPaise)
	}

	_ = env.svc.PromoteTrip(ctx, trip.ID)
	b1, err := env.store.ActiveBookingForUser(ctx, trip.ID, u1.ID)
	if err != nil || b1.State != domain.BookingSeatHeld || b1.SeatCount != 6 || b1.AmountPaise != 600_00 {
		t.Fatalf("expected 6-seat SEAT_HELD with 60000 paise, got %+v (err=%v)", b1, err)
	}

	// Pay for Booking #1.
	_, payRaw1 := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+b1.ID+"/pay", tok1, nil,
		map[string]string{"Idempotency-Key": b1.IdempotencyKey})
	var sess1 booking.CheckoutSession
	_ = json.Unmarshal(payRaw1, &sess1)
	env.sendWebhook(t, "evt_fam_1", "payment.captured", sess1.Payment.GatewayOrderID, "pay_fam_1", 600_00, env.cfg.MockWebhookSecret)

	// Verify /queue/me after CONFIRMED NEVER returns 0 amount_paise and includes confirmed_bookings!
	_, qMeRaw := env.doJSON(t, http.MethodGet, "/api/v1/trips/"+trip.ID+"/queue/me", tok1, nil, nil)
	var qMeResp struct {
		Queue booking.QueueStatus `json:"queue"`
	}
	_ = json.Unmarshal(qMeRaw, &qMeResp)
	if qMeResp.Queue.State != domain.BookingConfirmed || qMeResp.Queue.AmountPaise != 600_00 || len(qMeResp.Queue.ConfirmedBookings) != 1 {
		t.Fatalf("expected CONFIRMED queue status with 60000 paise, got %+v", qMeResp.Queue)
	}

	// 2. Repeat booking: Rider 1 books the remaining 2 seats on the SAME bus -> sells out bus (COMPLETE)!
	rCode, rRaw := env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", tok1, map[string]any{"seat_count": 2}, nil)
	if rCode != http.StatusOK {
		t.Fatalf("repeat booking join failed (%d): %s", rCode, string(rRaw))
	}
	_ = env.svc.PromoteTrip(ctx, trip.ID)
	b2, err := env.store.ActiveBookingForUser(ctx, trip.ID, u1.ID)
	if err != nil || b2.SeatCount != 2 {
		t.Fatalf("expected 2-seat repeat hold, got %+v (err=%v)", b2, err)
	}
	_, payRaw2 := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+b2.ID+"/pay", tok1, nil,
		map[string]string{"Idempotency-Key": b2.IdempotencyKey})
	var sess2 booking.CheckoutSession
	_ = json.Unmarshal(payRaw2, &sess2)
	env.sendWebhook(t, "evt_fam_2", "payment.captured", sess2.Payment.GatewayOrderID, "pay_fam_2", 200_00, env.cfg.MockWebhookSecret)

	tripSoldOut, _ := env.store.GetTrip(ctx, trip.ID)
	if tripSoldOut.Status != domain.TripComplete || tripSoldOut.SoldSeats != 8 {
		t.Fatalf("expected COMPLETE trip with 8 sold seats, got %+v", tripSoldOut)
	}

	// 3. Partial seat cancellation on Booking #1 (cancel 2 of the 6 seats).
	seats1, _ := env.store.LiveBookingSeats(ctx, b1.ID)
	cancelIDs := []string{seats1[0].SeatID, seats1[1].SeatID}
	cCode, cRaw := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+b1.ID+"/cancel", tok1, map[string]any{
		"seat_ids": cancelIDs,
		"reason":   "Two friends dropped out",
	}, nil)
	if cCode != http.StatusOK {
		t.Fatalf("partial cancel failed (%d): %s", cCode, string(cRaw))
	}
	var partialView bookingView
	_ = json.Unmarshal(cRaw, &partialView)
	if partialView.Booking.State != domain.BookingConfirmed || partialView.Booking.SeatCount != 4 || partialView.Booking.AmountPaise != 400_00 {
		t.Fatalf("expected 4 remaining CONFIRMED seats at 40000 paise, got %+v", partialView.Booking)
	}
	if partialView.Refund == nil || partialView.Refund.Status != "PROCESSED" {
		t.Fatalf("expected PROCESSED partial refund, got %+v", partialView.Refund)
	}

	// Trip must have automatically reopened COMPLETE -> OPEN, allowing Rider 2 to book the 2 freed seats!
	tripReopened, _ := env.store.GetTrip(ctx, trip.ID)
	if tripReopened.Status != domain.TripOpen || tripReopened.AvailableSeats != 2 {
		t.Fatalf("expected trip reopened to OPEN with 2 available seats, got %+v", tripReopened)
	}
	wCode, _ := env.doJSON(t, http.MethodPost, "/api/v1/trips/"+trip.ID+"/queue/join", tok2, map[string]any{"seat_count": 2}, nil)
	if wCode != http.StatusOK {
		t.Fatalf("expected Rider 2 to join reopened bus, got %d", wCode)
	}
	_ = env.svc.PromoteTrip(ctx, trip.ID)

	// 4. Full cancellation of Booking #2 -> state CANCELLED, historical seats preserved in AllSeats, amount non-zero!
	fCode, fRaw := env.doJSON(t, http.MethodPost, "/api/v1/bookings/"+b2.ID+"/cancel", tok1, map[string]any{
		"reason": "Change of plans",
	}, nil)
	if fCode != http.StatusOK {
		t.Fatalf("full cancel failed (%d): %s", fCode, string(fRaw))
	}
	var fullCancelView bookingView
	_ = json.Unmarshal(fRaw, &fullCancelView)
	if fullCancelView.Booking.State != domain.BookingCancelled || fullCancelView.Booking.AmountPaise != 200_00 {
		t.Fatalf("expected CANCELLED booking preserving 20000 paise, got %+v", fullCancelView.Booking)
	}
	if len(fullCancelView.AllSeats) != 2 {
		t.Fatalf("expected historical seats preserved in AllSeats, got %+v", fullCancelView.AllSeats)
	}
}
