import { useEffect, useState } from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { ArrowLeftIcon, ArrowRightIcon, ClockIcon, PrintIcon, ShieldIcon, TicketIcon } from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { useAuth } from "../lib/auth";
import {
  bookingLabel,
  bookingTone,
  busTypeLabel,
  dateOnly,
  money,
  timeOnly,
} from "../lib/format";
import type { BookingView } from "../lib/types";

export function BookingPage() {
  const { bookingId } = useParams<{ bookingId: string }>();
  const [searchParams] = useSearchParams();
  const stripeSessionId = searchParams.get("stripe_session_id") ?? "";
  const id = bookingId ?? "";
  const { user, ready, openAuth } = useAuth();
  const [view, setView] = useState<BookingView | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!ready || !user || !id) return;
    let alive = true;
    setLoading(true);
    const load = stripeSessionId
      ? api.verifyPayment(id, { stripe_session_id: stripeSessionId }).catch(() => api.getBooking(id))
      : api.getBooking(id);
    load
      .then((res) => {
        if (alive) setView(res);
      })
      .catch((err: unknown) => {
        if (alive) setError(err instanceof ApiError ? err.message : "Could not load this booking.");
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [ready, user, id, stripeSessionId]);

  if (ready && !user) {
    return (
      <div className="container page">
        <div className="empty-state">
          <TicketIcon size={32} />
          <h1>Sign in to view this booking</h1>
          <button type="button" className="btn btn-primary" onClick={openAuth}>
            Sign in
          </button>
        </div>
      </div>
    );
  }

  if (loading) {
    return (
      <div className="container page">
        <div className="skeleton-card" />
      </div>
    );
  }

  if (error || !view) {
    return (
      <div className="container page">
        <div className="empty-state">
          <h2>Booking not found</h2>
          <p className="muted">{error || "It may belong to another account."}</p>
          <Link to="/bookings" className="btn btn-primary">
            Back to my tickets
          </Link>
        </div>
      </div>
    );
  }

  const { booking, trip, seats, payment, refund, ticket } = view;
  const seatLabels = seats.map((seat) => seat.label);

  return (
    <div className="container page booking-page">
      <Link to="/bookings" className="back-link">
        <ArrowLeftIcon size={16} /> My tickets
      </Link>

      <header className="page-head">
        <div>
          <span className="eyebrow">Booking</span>
          <h1 className="page-title">
            {trip ? (
              <>
                {trip.origin_city} <ArrowRightIcon size={20} /> {trip.destination_city}
              </>
            ) : (
              "Bus booking"
            )}
          </h1>
          <p className="muted">
            {trip ? `${dateOnly(trip.departure_at)} · ${trip.operator_name}` : "Departure details unavailable"}
          </p>
        </div>
        <span className={`badge badge-${bookingTone(booking.state)}`}>{bookingLabel(booking.state)}</span>
      </header>

      {ticket ? (
        <div className="ticket-wrap">
          <article className="eticket">
            <div className="eticket-head">
              <div>
                <span className="eticket-brand">PayQueue</span>
                <span className="muted small">E-ticket · {ticket.operator}</span>
              </div>
              <div className="eticket-pnr">
                <span className="muted small">PNR</span>
                <strong>{ticket.pnr}</strong>
              </div>
            </div>

            <div className="eticket-route">
              <div>
                <strong>{timeOnly(ticket.departure_at)}</strong>
                <span>{ticket.origin}</span>
              </div>
              <div className="eticket-track">
                <span>{ticket.bus_name}</span>
                <div className="dashed-track" />
                <span className="muted small">{busTypeLabel(ticket.bus_type)}</span>
              </div>
              <div className="align-right">
                <strong>{timeOnly(ticket.arrival_at)}</strong>
                <span>{ticket.destination}</span>
              </div>
            </div>

            <div className="eticket-grid">
              <div>
                <span className="muted small">Passenger</span>
                <strong>{ticket.passenger}</strong>
              </div>
              <div>
                <span className="muted small">Seats</span>
                <strong>{ticket.seats.join(", ")}</strong>
              </div>
              <div>
                <span className="muted small">Date</span>
                <strong>{dateOnly(ticket.departure_at)}</strong>
              </div>
              <div>
                <span className="muted small">Fare paid</span>
                <strong>{money(ticket.amount_paise)}</strong>
              </div>
            </div>

            <div className="barcode" aria-hidden="true" />
            <div className="eticket-foot">
              <span className="muted small">
                <ShieldIcon size={13} /> Show this PNR at boarding. Seat allocation is final.
              </span>
              <span className="muted small">Issued {new Date(ticket.issued_at).toLocaleString("en-IN")}</span>
            </div>
          </article>

          <div className="ticket-actions">
            <button type="button" className="btn btn-primary" onClick={() => window.print()}>
              <PrintIcon size={16} /> Print / save PDF
            </button>
            {trip ? (
              <Link to={`/trips/${trip.id}`} className="btn btn-ghost">
                View departure
              </Link>
            ) : null}
          </div>
        </div>
      ) : (
        <div className="status-panel card">
          <div className="status-panel-head">
            <div>
              <span className="eyebrow">Current state</span>
              <h2>{bookingLabel(booking.state)}</h2>
            </div>
            <span className={`badge badge-${bookingTone(booking.state)}`}>{booking.state}</span>
          </div>

          <div className="status-grid">
            <div>
              <span className="muted small">Seats</span>
              <strong>{seatLabels.length > 0 ? seatLabels.join(", ") : "—"}</strong>
            </div>
            <div>
              <span className="muted small">Amount</span>
              <strong>{money(booking.amount_paise)}</strong>
            </div>
            <div>
              <span className="muted small">Queue token</span>
              <strong>#{booking.queue_token}</strong>
            </div>
            <div>
              <span className="muted small">Payment</span>
              <strong>{payment ? payment.status : "not started"}</strong>
            </div>
            {booking.request_timestamp ? (
              <div>
                <span className="muted small">
                  {booking.lb_timestamp_ns ? "LB NTP timestamp" : "Request timestamp"}
                </span>
                <strong>{new Date(booking.request_timestamp).toISOString().replace("T", " ").replace("Z", " UTC")}</strong>
              </div>
            ) : null}
          </div>

          {booking.state === "SEAT_HELD" || booking.state === "PAYMENT_PENDING" ? (
            <p className="muted">
              <ClockIcon size={14} /> These seats are held while the payment is in progress. If the hold
              expires, they are released and the next rider is promoted.
            </p>
          ) : null}

          {refund ? (
            <div className="refund-note">
              <strong>Refund {refund.status.toLowerCase()}</strong>
              <p>
                {money(refund.amount_paise)} · {refund.reason}
              </p>
            </div>
          ) : null}

          {booking.failure_code ? (
            <p className="muted small">Reason code: {booking.failure_code}</p>
          ) : null}

          {trip ? (
            <Link to={`/trips/${trip.id}`} className="btn btn-primary">
              Back to departure <ArrowRightIcon size={16} />
            </Link>
          ) : null}
        </div>
      )}
    </div>
  );
}
