import { useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { ArrowLeftIcon, ArrowRightIcon, BusIcon, ClockIcon, SearchIcon, WifiIcon } from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { dateOnly, duration, money, timeOnly, tripLabel } from "../lib/format";
import type { Trip } from "../lib/types";

function seatTone(trip: Trip): string {
  if (trip.status === "COMPLETE") return "badge-danger";
  if (trip.available_seats === 0) return "badge-danger";
  if (trip.available_seats <= 5) return "badge-warn";
  return "badge-success";
}

export function TripsPage() {
  const [params] = useSearchParams();
  const from = params.get("from") ?? "";
  const to = params.get("to") ?? "";
  const date = params.get("date") ?? "";
  const [trips, setTrips] = useState<Trip[]>([]);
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
            {date ? dateOnly(`${date}T00:00:00`) : "Next few days"} · {trips.length} bus
            {trips.length === 1 ? "" : "es"}
          </p>
        </div>
        <Link to="/" className="btn btn-ghost">
          <SearchIcon size={16} /> New search
        </Link>
      </header>

      {error ? <div className="form-error">{error}</div> : null}

      {loading ? (
        <div className="trip-list">
          {Array.from({ length: 3 }).map((_, index) => (
            <div key={index} className="trip-row skeleton tall" />
          ))}
        </div>
      ) : trips.length === 0 ? (
        <div className="empty-state">
          <BusIcon size={34} />
          <h2>No departures for this route</h2>
          <p className="muted">Try another date or a nearby city. New inventory is added by the operator.</p>
          <Link to="/" className="btn btn-primary">
            Back to search
          </Link>
        </div>
      ) : (
        <div className="trip-list">
          {trips.map((trip) => {
            const soldPercent =
              trip.total_seats > 0 ? Math.round((trip.sold_seats / trip.total_seats) * 100) : 0;
            const disabled = trip.status === "COMPLETE" || trip.status === "CLOSED";
            return (
              <article className="trip-row" key={trip.id}>
                <div className="trip-row-main">
                  <div className="trip-operator">
                    <span className="operator-mark">{trip.operator_name.slice(0, 1)}</span>
                    <div>
                      <strong>{trip.operator_name}</strong>
                      <span className="muted small">{trip.bus_name}</span>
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
                    <span className="badge badge-neutral">{trip.bus_type.replaceAll("_", " ")}</span>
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
                    <span className="muted small">{trip.available_seats} left</span>
                  </div>
                  {disabled ? (
                    <button type="button" className="btn btn-ghost" disabled>
                      Sale closed
                    </button>
                  ) : (
                    <Link to={`/trips/${trip.id}`} className="btn btn-primary">
                      Select seats <ArrowRightIcon size={16} />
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
