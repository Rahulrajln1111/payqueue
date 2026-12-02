import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { ArrowRightIcon, TicketIcon } from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { useAuth } from "../lib/auth";
import { bookingLabel, bookingTone, dateOnly, money, timeOnly } from "../lib/format";
import type { BookingView } from "../lib/types";

export function BookingsPage() {
  const { user, ready, openAuth } = useAuth();
  const [views, setViews] = useState<BookingView[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!ready) return;
    if (!user) {
      setViews([]);
      setLoading(false);
      return;
    }
    let alive = true;
    setLoading(true);
    setError("");
    api
      .listBookings()
      .then((res) => {
        if (alive) setViews(res.bookings);
      })
      .catch((err: unknown) => {
        if (alive) setError(err instanceof ApiError ? err.message : "Could not load your bookings.");
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [ready, user]);

  if (ready && !user) {
    return (
      <div className="container page">
        <div className="empty-state">
          <TicketIcon size={34} />
          <h1>Your tickets live here</h1>
          <p className="muted">Sign in to see your holds, bookings and e-tickets.</p>
          <button type="button" className="btn btn-primary" onClick={openAuth}>
            Sign in
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="container page">
      <header className="page-head">
        <div>
          <span className="eyebrow">Your journeys</span>
          <h1 className="page-title">My tickets</h1>
          <p className="muted">Every booking, from the queue to the boarding gate.</p>
        </div>
        <Link to="/trips" className="btn btn-ghost">
          Book another seat <ArrowRightIcon size={16} />
        </Link>
      </header>

      {error ? <div className="form-error">{error}</div> : null}

      {loading ? (
        <div className="booking-list">
          {Array.from({ length: 2 }).map((_, index) => (
            <div key={index} className="booking-row skeleton tall" />
          ))}
        </div>
      ) : views.length === 0 ? (
        <div className="empty-state">
          <TicketIcon size={34} />
          <h2>No bookings yet</h2>
          <p className="muted">Join a sale and your queue position and ticket will appear here.</p>
          <Link to="/trips" className="btn btn-primary">
            Find a bus
          </Link>
        </div>
      ) : (
        <div className="booking-list">
          {views.map((view) => {
            const trip = view.trip;
            const labels = view.seats.map((seat) => seat.label);
            return (
              <article className="booking-row" key={view.booking.id}>
                <div className="booking-row-main">
                  <div className="booking-route">
                    <strong>
                      {trip ? trip.origin_city : "Trip"} <ArrowRightIcon size={16} />{" "}
                      {trip ? trip.destination_city : ""}
                    </strong>
                    <span className="muted small">
                      {trip ? `${trip.operator_name} · ${trip.bus_name}` : "Departure details unavailable"}
                    </span>
                  </div>
                  <div className="booking-meta">
                    <span>
                      {trip ? dateOnly(trip.departure_at) : "—"} ·{" "}
                      {trip ? timeOnly(trip.departure_at) : "—"}
                    </span>
                    <span className={labels.length > 0 ? "" : "muted"}>
                      {labels.length > 0 ? `Seats ${labels.join(", ")}` : "No seats held"}
                    </span>
                  </div>
                </div>
                <div className="booking-row-side">
                  <span className={`badge badge-${bookingTone(view.booking.state)}`}>
                    {bookingLabel(view.booking.state)}
                  </span>
                  <div className="booking-amount">
                    <strong>{money(view.booking.amount_paise)}</strong>
                    {view.booking.confirmed_at ? <span className="muted small">paid</span> : null}
                  </div>
                  <Link to={`/bookings/${view.booking.id}`} className="btn btn-ghost btn-sm">
                    {view.booking.state === "CONFIRMED" ? "View ticket" : "View"}
                  </Link>
                </div>
              </article>
            );
          })}
        </div>
      )}
    </div>
  );
}
