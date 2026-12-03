import { useMemo } from "react";
import type { Seat } from "../lib/types";
import { money } from "../lib/format";

interface Props {
  seats: Seat[];
  selected: string[];
  ownedIds?: string[];
  requestedIds?: string[];
  onToggle: (seat: Seat) => void;
  maxSelectable: number;
  disabled?: boolean;
}

const deckNames: Record<string, string> = {
  LOWER: "Lower deck",
  UPPER: "Upper deck",
};

export function SeatMap({
  seats,
  selected,
  ownedIds = [],
  requestedIds = [],
  onToggle,
  maxSelectable,
  disabled,
}: Props) {
  const ownedSet = useMemo(() => new Set(ownedIds), [ownedIds]);
  const requestedSet = useMemo(() => new Set(requestedIds), [requestedIds]);

  const decks = useMemo(() => {
    const grouped = new Map<string, Map<number, Seat[]>>();
    for (const seat of seats) {
      if (!grouped.has(seat.deck)) grouped.set(seat.deck, new Map());
      const rows = grouped.get(seat.deck);
      if (!rows) continue;
      if (!rows.has(seat.row)) rows.set(seat.row, []);
      rows.get(seat.row)?.push(seat);
    }
    return Array.from(grouped.entries())
      .sort(([a], [b]) => (a === b ? 0 : a === "LOWER" ? -1 : 1))
      .map(([deck, rows]) => ({
        deck,
        rows: Array.from(rows.entries())
          .sort(([a], [b]) => a - b)
          .map(([row, rowSeats]) => ({
            row,
            seats: rowSeats.sort((a, b) => a.col - b.col),
          })),
      }));
  }, [seats]);

  if (seats.length === 0) {
    return <div className="seatmap-empty">Seat map is loading…</div>;
  }

  return (
    <div className="seatmap">
      <div className="seatmap-cabin">
        <div className="cabin-nose" aria-hidden="true">
          <span className="steering" />
          <span className="driver-label">Driver</span>
        </div>
      </div>
      {decks.map(({ deck, rows }) => (
        <div className="seat-deck" key={deck}>
          <div className="deck-head">
            <span>{deckNames[deck] ?? deck}</span>
            <span className="deck-count">
              {seats.filter((seat) => seat.deck === deck).length} seats
            </span>
          </div>
          <div className="seat-rows">
            {rows.map(({ row, seats: rowSeats }) => (
              <div className="seat-row" key={`${deck}-${row}`}>
                <span className="row-number">{row}</span>
                {rowSeats.map((seat) => {
                  const isSelected = selected.includes(seat.id);
                  const isOwned = ownedSet.has(seat.id);
                  const isRequested = !isSelected && !isOwned && requestedSet.has(seat.id);
                  const isSold = seat.status === "SOLD";
                  const isHeld = seat.status === "HELD";
                  const limitReached = !isSelected && selected.length >= maxSelectable;
                  const isDisabled = disabled || isSold || isHeld || limitReached;
                  const classes = [
                    "seat",
                    seat.seat_type === "SLEEPER" ? "seat-sleeper" : "seat-seater",
                    isSelected ? "is-selected" : "",
                    isOwned ? "is-owned" : "",
                    isRequested ? "is-requested" : "",
                    isSold && !isOwned ? "is-sold" : "",
                    isHeld ? "is-held" : "",
                    isDisabled && !isSold && !isHeld ? "is-disabled" : "",
                  ]
                    .filter(Boolean)
                    .join(" ");
                  return (
                    <span className="seat-slot" key={seat.id}>
                      {seat.col === 2 && <span className="aisle" aria-hidden="true" />}
                      <button
                        type="button"
                        className={classes}
                        onClick={() => onToggle(seat)}
                        disabled={isDisabled}
                        aria-pressed={isSelected}
                        aria-label={`Seat ${seat.label}, ${money(seat.fare_paise)}, ${
                          isOwned
                            ? "booked by you"
                            : isSold
                              ? "sold"
                              : isHeld
                                ? "on hold"
                                : isSelected
                                  ? "selected"
                                  : "available"
                        }`}
                        title={`${seat.label} · ${seat.seat_type === "SLEEPER" ? "Sleeper" : "Seater"} · ${money(seat.fare_paise)}${
                          isOwned ? " (Booked by you)" : ""
                        }`}
                      >
                        <span className="seat-label">{seat.label}</span>
                        <span className="seat-price">{isOwned ? "Yours" : money(seat.fare_paise)}</span>
                      </button>
                    </span>
                  );
                })}
              </div>
            ))}
          </div>
        </div>
      ))}
      <div className="seat-legend">
        <span>
          <i className="legend-dot available" /> Available
        </span>
        <span>
          <i className="legend-dot selected" /> Selected
        </span>
        {ownedIds.length > 0 ? (
          <span>
            <i className="legend-dot owned" /> Booked by you
          </span>
        ) : null}
        <span>
          <i className="legend-dot held" /> On hold
        </span>
        <span>
          <i className="legend-dot sold" /> Sold
        </span>
      </div>
    </div>
  );
}
