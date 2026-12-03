// Command seed creates a realistic demo dataset: operators, buses, routes, a week of
// sales, a flash sale for the queue demo, and two accounts. It is idempotent.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/payqueue/busqueue/internal/auth"
	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/store"
)

var ist = time.FixedZone("IST", 5*3600+1800)

type operatorSeed struct {
	Name string
	Code string
}

type busSeed struct {
	Operator string
	Name     string
	Type     string
	Reg      string
	Features []string
}

type routeSeed struct {
	From, To string
	KM       int
	Minutes  int
	Fare     int64 // rupees
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	dsn := env("DATABASE_URL", "postgres://busqueue:busqueue@localhost:5432/busqueue?sslmode=disable")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	st, err := store.Open(ctx, dsn, log)
	if err != nil {
		log.Error("open database", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	operators := []operatorSeed{
		{"VRL Travels", "VRL"},
		{"SRS Travels", "SRS"},
		{"KSRTC", "KSRTC"},
		{"IntrCity SmartBus", "INTRCITY"},
		{"PayQueue Express", "PQX"},
	}
	opIDs := map[string]string{}
	for _, op := range operators {
		var id string
		err := st.Pool.QueryRow(ctx, `
			INSERT INTO operators (name, code) VALUES ($1, $2)
			ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name
			RETURNING id`, op.Name, op.Code).Scan(&id)
		if err != nil {
			log.Error("seed operator", "err", err, "code", op.Code)
			os.Exit(1)
		}
		opIDs[op.Code] = id
	}

	buses := []busSeed{
		{"VRL", "Volvo B11R Multi-Axle", "AC_SLEEPER", "KA01AB1111", []string{"Wi-Fi", "Charging point", "Blanket", "Water bottle"}},
		{"SRS", "Scania Metrolink", "AC_SEATER", "KA05CD2222", []string{"Wi-Fi", "Charging point", "Reading light"}},
		{"SRS", "Bharat Benz Sleeper", "NON_AC_SLEEPER", "KA51EF3333", []string{"Charging point", "Blanket"}},
		{"KSRTC", "Airavat Club Class", "AC_SEATER", "KA57GH4444", []string{"Wi-Fi", "Charging point", "Emergency exit"}},
		{"KSRTC", "Rajahamsa", "NON_AC_SEATER", "KA57IJ5555", []string{"Charging point"}},
		{"INTRCITY", "Volvo 9600 Sleeper", "AC_SLEEPER", "MH12KL6666", []string{"Wi-Fi", "Charging point", "Cabin"}},
		{"VRL", "Ashok Leyland Seater", "NON_AC_SEATER", "GJ01MN7777", []string{"Charging point"}},
		{"PQX", "PayQueue Express", "AC_SLEEPER", "KA09PQ8888", []string{"Wi-Fi", "Charging point", "Cabin", "Priority boarding"}},
	}
	busIDs := map[string]string{}
	for _, b := range buses {
		var id string
		err := st.Pool.QueryRow(ctx, `
			SELECT id FROM buses WHERE operator_id = $1 AND name = $2`, opIDs[b.Operator], b.Name).Scan(&id)
		if err == nil && id != "" {
			busIDs[b.Name] = id
			continue
		}
		seatCount := len(store.BuildSeatPlan(b.Type, 0))
		err = st.Pool.QueryRow(ctx, `
			INSERT INTO buses (operator_id, name, bus_type, registration, total_seats, amenities)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
			opIDs[b.Operator], b.Name, b.Type, b.Reg, seatCount, b.Features).Scan(&id)
		if err != nil {
			log.Error("seed bus", "err", err, "bus", b.Name)
			os.Exit(1)
		}
		busIDs[b.Name] = id
	}

	routes := []routeSeed{
		{"Bengaluru", "Chennai", 350, 360, 899},
		{"Chennai", "Bengaluru", 350, 360, 899},
		{"Mumbai", "Pune", 150, 210, 499},
		{"Pune", "Mumbai", 150, 210, 499},
		{"Hyderabad", "Bengaluru", 570, 540, 1299},
		{"Bengaluru", "Hyderabad", 570, 540, 1299},
		{"Delhi", "Jaipur", 280, 300, 749},
		{"Jaipur", "Delhi", 280, 300, 749},
	}
	routeIDs := make([]string, len(routes))
	for i, r := range routes {
		var id string
		err := st.Pool.QueryRow(ctx, `
			INSERT INTO routes (origin_city, destination_city, distance_km, duration_minutes)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (origin_city, destination_city)
			DO UPDATE SET distance_km = EXCLUDED.distance_km, duration_minutes = EXCLUDED.duration_minutes
			RETURNING id`, r.From, r.To, r.KM, r.Minutes).Scan(&id)
		if err != nil {
			log.Error("seed route", "err", err)
			os.Exit(1)
		}
		routeIDs[i] = id
	}

	busForRoute := []string{
		"Volvo B11R Multi-Axle", "Scania Metrolink", "Volvo 9600 Sleeper", "Ashok Leyland Seater",
		"Bharat Benz Sleeper", "Airavat Club Class", "Rajahamsa", "Ashok Leyland Seater",
	}
	now := time.Now().In(ist)
	createdTrips, createdSeats := 0, 0
	for day := 0; day < 7; day++ {
		for ri, route := range routes {
			busName := busForRoute[ri]
			busType := busTypeOf(buses, busName)
			for _, slot := range [][2]int{{6, 30}, {21, 15}} {
				// Stagger departures a few minutes per route so a bus type reused on two
				// routes still yields two distinct trips (and never violates the
				// (bus_id, departure_at) uniqueness constraint).
				dep := time.Date(now.Year(), now.Month(), now.Day()+day, slot[0], slot[1]+ri*3, 0, 0, ist)
				if dep.Before(now.Add(2 * time.Hour)) {
					continue
				}
				fare := route.Fare*100 + int64(ri)*10_000
				plan := store.BuildSeatPlan(busType, fare)
				trip, err := st.CreateTrip(ctx, store.CreateTripInput{
					RouteID:         routeIDs[ri],
					BusID:           busIDs[busName],
					DepartureAt:     dep,
					ArrivalAt:       dep.Add(time.Duration(route.Minutes) * time.Minute),
					SaleOpenAt:      now.Add(-1 * time.Hour),
					BaseFarePaise:   fare,
					HoldTTLSeconds:  300,
					MaxSeatsPerUser: 6,
					Seats:           plan,
				})
				if errors.Is(err, store.ErrConflict) {
					continue
				}
				if err != nil {
					log.Error("seed trip", "err", err, "route", route.From+"-"+route.To)
					continue
				}
				if _, err := st.SetTripStatus(ctx, trip.ID, domain.TripScheduled, domain.TripOpen); err != nil {
					log.Error("open seeded trip", "err", err)
				}
				createdTrips++
				createdSeats += len(plan)
			}
		}
	}

	// Flash sale: a deliberately tiny inventory that opens a few minutes from now, so
	// the dual-queue behaviour can be demonstrated with hundreds of waiting users.
	flashDep := time.Date(now.Year(), now.Month(), now.Day()+1, 23, 0, 0, 0, ist)
	flashPlan := store.BuildSeatPlan("AC_SLEEPER", 129900)
	flash, err := st.CreateTrip(ctx, store.CreateTripInput{
		RouteID:         routeIDs[0],
		BusID:           busIDs["PayQueue Express"],
		DepartureAt:     flashDep,
		ArrivalAt:       flashDep.Add(6 * time.Hour),
		SaleOpenAt:      now.Add(3 * time.Minute),
		BaseFarePaise:   129900,
		HoldTTLSeconds:  240,
		MaxSeatsPerUser: 6,
		Seats:           flashPlan,
	})
	switch {
	case errors.Is(err, store.ErrConflict):
		log.Info("flash sale already seeded")
	case err != nil:
		log.Error("seed flash trip", "err", err)
	default:
		log.Info("flash sale seeded", "trip_id", flash.ID, "seats", len(flashPlan),
			"sale_open_at", flash.SaleOpenAt.Format(time.RFC3339))
	}

	adminHash, _ := auth.NewManager("seed-only-secret-0123456789abcdef", time.Hour).HashPassword("Admin@12345")
	riderHash, _ := auth.NewManager("seed-only-secret-0123456789abcdef", time.Hour).HashPassword("Rider@12345")
	ensureUser(ctx, st, log, "admin@payqueue.dev", adminHash, "Ops Admin", domain.RoleAdmin)
	ensureUser(ctx, st, log, "rider@payqueue.dev", riderHash, "Razz Rider", domain.RoleUser)

	var totalTrips, totalSeats int
	_ = st.Pool.QueryRow(ctx, `SELECT count(*) FROM trips`).Scan(&totalTrips)
	_ = st.Pool.QueryRow(ctx, `SELECT count(*) FROM seats`).Scan(&totalSeats)
	fmt.Println()
	fmt.Println("Seed complete")
	fmt.Printf("  trips: %d (new today: %d)   seats: %d (new: %d)\n", totalTrips, createdTrips, totalSeats, createdSeats)
	fmt.Printf("  rider login : rider@payqueue.dev / Rider@12345\n")
	fmt.Printf("  admin login : admin@payqueue.dev / Admin@12345\n")
	if flash != nil {
		fmt.Printf("  flash sale  : %s  (opens %s, %d seats, 4-min holds)\n",
			flash.ID, flash.SaleOpenAt.In(ist).Format("15:04"), len(flashPlan))
	}
	fmt.Println()
}

func busTypeOf(buses []busSeed, name string) string {
	for _, b := range buses {
		if b.Name == name {
			return b.Type
		}
	}
	return "AC_SEATER"
}

func ensureUser(ctx context.Context, st *store.Store, log *slog.Logger, email, hash, name string, role domain.Role) {
	if _, err := st.GetUserByEmail(ctx, email); err == nil {
		return
	}
	_, err := st.CreateUser(ctx, store.CreateUserInput{
		Email: email, PasswordHash: hash, FullName: name, Phone: "+919876543210",
		Role: role, MaxSeatsPerBooking: 6,
	})
	if err != nil && !errors.Is(err, store.ErrEmailTaken) {
		log.Error("seed user", "err", err, "email", email)
	}
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}
