import { useEffect, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { ArrowLeftIcon, ArrowRightIcon, BusIcon, ClockIcon, SearchIcon, WifiIcon } from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { busTypeLabel, dateOnly, duration, isoDate, money, timeOnly, tripLabel } from "../lib/format";
import type { Trip } from "../lib/types";

function seatTone(trip: Trip): string {
  if (trip.status === "COMPLETE") return "badge-danger";
  if (trip.available_seats === 0) return "badge-danger";
  if (trip.available_seats <= 5) return "badge-warn";
  return "badge-success";
}

type CoachFilter = "ALL" | "AC" | "SLEEPER" | "SEATER";
type SortBy = "departure" | "price_asc" | "seats_desc";

export function TripsPage() {
  const [params, setParams] = useSearchParams();
  const from = params.get("from") ?? "";
  const to = params.get("to") ?? "";
  const date = params.get("date") ?? "";
  const [trips, setTrips] = useState<Trip[]>([]);
  const [coachFilter, setCoachFilter] = useState<CoachFilter>("ALL");
  const [sortBy, setSortBy] = useState<SortBy>("departure");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    let alive = true;
    setLoading(true);
    setError("");
    api
      .listTrips({ from, to, date })
      .then((res) => {
        if (alive) setTrips(res.trips);
      })
      .catch((err: unknown) => {
        if (!alive) return;
        setError(err instanceof ApiError ? err.message : "Could not load departures.");
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [from, to, date]);

  const updateDate = (nextDate: string) => {
    const next = new URLSearchParams(params);
    if (nextDate) next.set("date", nextDate);
    else next.delete("date");
    setParams(next);
  };

  const clearRoute = () => {
    setParams(new URLSearchParams());
  };

  const displayedTrips = useMemo(() => {
    const filtered = trips.filter((t) => {
      if (coachFilter === "AC") return t.bus_type.startsWith("AC_");
      if (coachFilter === "SLEEPER") return t.bus_type.includes("SLEEPER");
      if (coachFilter === "SEATER") return t.bus_type.includes("SEATER");
      return true;
    });
    return [...filtered].sort((a, b) => {
      if (sortBy === "price_asc") return a.base_fare_paise - b.base_fare_paise;
      if (sortBy === "seats_desc") return b.available_seats - a.available_seats;
      return new Date(a.departure_at).getTime() - new Date(b.departure_at).getTime();
    });
  }, [trips, coachFilter, sortBy]);

  const routeLabel = from && to ? `${from} → ${to}` : "All departures";

  return (
    <div className="container page">
      <Link to="/" className="back-link">
        <ArrowLeftIcon size={16} /> Change search
      </Link>

      <header className="page-head">
        <div>
          <span className="eyebrow">Available departures</span>
          <h1 className="page-title">{routeLabel}</h1>
          <p className="muted">
            {date ? dateOnly(`${date}T00:00:00`) : "Upcoming departures"} · {displayedTrips.length} bus
            {displayedTrips.length === 1 ? "" : "es"}
          </p>
        </div>
        <div className="row-actions">
          {(from || to || date) ? (
            <button type="button" className="btn btn-ghost btn-sm" onClick={clearRoute}>
              Show all routes
            </button>
          ) : null}
          <Link to="/" className="btn btn-ghost btn-sm">
            <SearchIcon size={15} /> Modify route
          </Link>
        </div>
      </header>

      <div className="trips-toolbar card">
        <div className="date-pills">
          <button
            type="button"
            className={`pill-btn ${date === "" ? "is-active" : ""}`}
            onClick={() => updateDate("")}
          >
            All dates
          </button>
          {[0, 1, 2, 3].map((offset) => {
            const d = isoDate(offset);
            const label = offset === 0 ? "Today" : offset === 1 ? "Tomorrow" : dateOnly(`${d}T00:00:00`).split(",")[0];
            return (
              <button
                key={d}
                type="button"
                className={`pill-btn ${date === d ? "is-active" : ""}`}
                onClick={() => updateDate(d)}
              >
                {label}
              </button>
            );
          })}
        </div>

        <div className="toolbar-right">
          <div className="coach-pills">
            {(["ALL", "AC", "SLEEPER", "SEATER"] as CoachFilter[]).map((cf) => (
              <button
                key={cf}
                type="button"
                className={`pill-btn sm ${coachFilter === cf ? "is-active" : ""}`}
                onClick={() => setCoachFilter(cf)}
              >
                {cf === "ALL" ? "All coaches" : cf === "AC" ? "A/C" : cf.charAt(0) + cf.slice(1).toLowerCase()}
              </button>
            ))}
          </div>
          <select
            className="sort-select"
            aria-label="Sort buses"
            value={sortBy}
            onChange={(e) => setSortBy(e.target.value as SortBy)}
          >
            <option value="departure">Sort: Earliest</option>
            <option value="price_asc">Sort: Lowest fare</option>
            <option value="seats_desc">Sort: Most seats</option>
          </select>
        </div>
      </div>

      {error ? <div className="form-error">{error}</div> : null}

      {loading ? (
        <div className="trip-list">
          {Array.from({ length: 3 }).map((_, index) => (
            <div key={index} className="trip-row skeleton tall" />
          ))}
        </div>
      ) : displayedTrips.length === 0 ? (
        <div className="empty-state">
          <BusIcon size={34} />
          <h2>No departures match these filters</h2>
          <p className="muted">Try switching to All dates or clearing coach filters to see more buses.</p>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => {
              setCoachFilter("ALL");
              updateDate("");
            }}
          >
            Show all dates &amp; coaches
          </button>
        </div>
      ) : (
        <div className="trip-list">
          {displayedTrips.map((trip) => {
            const soldPercent =
              trip.total_seats > 0 ? Math.round((trip.sold_seats / trip.total_seats) * 100) : 0;
            const disabled = trip.status === "CLOSED";
            return (
              <article className="trip-row" key={trip.id}>
                <div className="trip-row-main">
                  <div className="trip-operator">
                    <span className="operator-mark">{trip.operator_name.slice(0, 1)}</span>
                    <div>
                      <strong>{trip.operator_name}</strong>
                      <span className="muted small">
                        {trip.bus_name} · {dateOnly(trip.departure_at)}
                      </span>
                    </div>
                  </div>

                  <div className="trip-route">
                    <div className="route-point">
                      <strong>{timeOnly(trip.departure_at)}</strong>
                      <span>{trip.origin_city}</span>
                    </div>
                    <div className="route-track">
                      <span className="route-duration">
                        <ClockIcon size={13} /> {duration(trip.duration_minutes)}
                      </span>
                      <div className="route-line">
                        <i className="route-dot" />
                        <i className="route-bar" />
                        <i className="route-dot" />
                      </div>
                      <span className="muted small">{trip.distance_km} km</span>
                    </div>
                    <div className="route-point align-right">
                      <strong>{timeOnly(trip.arrival_at)}</strong>
                      <span>{trip.destination_city}</span>
                    </div>
                  </div>

                  <div className="trip-tags">
                    <span className="badge badge-neutral">{busTypeLabel(trip.bus_type)}</span>
                    <span className="tag">Up to {trip.max_seats_per_user} seats/booking</span>
                    {(trip.amenities ?? []).slice(0, 2).map((amenity) => (
                      <span key={amenity} className="tag">
                        <WifiIcon size={12} /> {amenity}
                      </span>
                    ))}
                  </div>
                </div>

                <div className="trip-row-side">
                  <div className="trip-price">
                    <strong>{money(trip.base_fare_paise)}</strong>
                    <span className="muted small">onwards</span>
                  </div>
                  <div className="seat-meter" aria-hidden="true">
                    <span style={{ width: `${soldPercent}%` }} />
                  </div>
                  <div className="seat-meter-labels">
                    <span className={`badge ${seatTone(trip)}`}>{tripLabel(trip.status)}</span>
                    <span className="muted small">
                      {trip.available_seats} free{trip.held_seats > 0 ? ` · ${trip.held_seats} held` : ""}
                    </span>
                  </div>
                  {disabled ? (
                    <button type="button" className="btn btn-ghost" disabled>
                      Sale closed
                    </button>
                  ) : (
                    <Link to={`/trips/${trip.id}`} className="btn btn-primary">
                      {trip.status === "COMPLETE" ? "View bus" : "Select seats"} <ArrowRightIcon size={16} />
                    </Link>
                  )}
                </div>
              </article>
            );
          })}
        </div>
      )}
    </div>
  );
}
