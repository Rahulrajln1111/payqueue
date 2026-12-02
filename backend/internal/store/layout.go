package store

import (
	"fmt"
	"strings"
)

// BuildSeatPlan produces the physical seat map for a bus type. Layouts are fixed so
// every sale of the same bus type has an identical, verifiable inventory:
//
//	SLEEPER: two decks, 5 rows × 3 columns (2 + 1 berth layout) = 30 berths
//	SEATER:  one deck,  9 rows × 4 columns (2 + 2)              = 36 seats
//
// Fares are derived from the trip base fare, not stored per route, so a fare change
// is a pricing decision on the trip instead of a data migration.
func BuildSeatPlan(busType string, baseFarePaise int64) []SeatSpec {
	sleeper := strings.Contains(busType, "SLEEPER")
	ac := strings.HasPrefix(busType, "AC_")
	premium := int64(0)
	if sleeper {
		premium += 30_000 // ₹300 berth premium
	}
	if ac {
		premium += 20_000 // ₹200 AC premium
	}
	fare := baseFarePaise + premium

	if sleeper {
		seats := make([]SeatSpec, 0, 30)
		decks := []struct {
			name string
			code string
		}{{"LOWER", "L"}, {"UPPER", "U"}}
		for _, deck := range decks {
			for row := 1; row <= 5; row++ {
				for col := 0; col < 3; col++ {
					label := fmt.Sprintf("%s%02d", deck.code, (row-1)*3+col+1)
					seatFare := fare
					if deck.name == "LOWER" {
						seatFare += 15_000 // lower berths are preferred
					}
					if col == 2 {
						seatFare += 10_000 // single berth
					}
					seats = append(seats, SeatSpec{
						Label: label, Deck: deck.name, Row: row, Col: col,
						SeatType: "SLEEPER", FarePaise: seatFare,
					})
				}
			}
		}
		return seats
	}

	seats := make([]SeatSpec, 0, 36)
	for row := 1; row <= 9; row++ {
		for col := 0; col < 4; col++ {
			label := fmt.Sprintf("%d%c", row, 'A'+rune(col))
			seatFare := fare
			if col == 0 || col == 3 {
				seatFare += 5_000 // window seats
			}
			seats = append(seats, SeatSpec{
				Label: label, Deck: "LOWER", Row: row, Col: col,
				SeatType: "SEATER", FarePaise: seatFare,
			})
		}
	}
	return seats
}
