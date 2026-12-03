import { useCallback, useEffect, useState } from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { CancelBookingModal } from "../components/CancelBookingModal";
import { CheckoutModal } from "../components/CheckoutModal";
import {
  ArrowLeftIcon,
  ArrowRightIcon,
  ClockIcon,
  LockIcon,
  PrintIcon,
  ShieldIcon,
  TicketIcon,
  XIcon,
} from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { useAuth } from "../lib/auth";
import { useToast } from "../lib/toast";
import {
  bookingLabel,
  bookingTone,
  busTypeLabel,
  dateOnly,
  money,
  timeOnly,
} from "../lib/format";
import type { BookingState, BookingView } from "../lib/types";

export function BookingPage() {
  const { bookingId } = useParams<{ bookingId: string }>();
  const [searchParams] = useSearchParams();
  const stripeSessionId = searchParams.get("stripe_session_id") ?? "";
  const id = bookingId ?? "";
  const { user, ready, openAuth } = useAuth();
  const { push } = useToast();
  const [view, setView] = useState<BookingView | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [cancelOpen, setCancelOpen] = useState(false);
  const [checkoutOpen, setCheckoutOpen] = useState(false);

  const refresh = useCallback(async () => {
    if (!id) return;
    try {
      const res = await api.getBooking(id);
      setView(res);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not load this booking.");
    }
  }, [id]);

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

  const onCancelled = (updated: BookingView) => {
    setCancelOpen(false);
    setView(updated);
    const latestRefund = updated.refunds?.[0] ?? updated.refund;
    if (updated.booking.state === "CANCELLED") {
      push(
        latestRefund
          ? `Ticket cancelled. Refund of ${money(latestRefund.amount_paise)} (${latestRefund.status.toLowerCase()}) initiated.`
          : "Ticket cancelled and seats released.",
        "success",
      );
    } else {
      push(
        latestRefund
          ? `Selected seat(s) cancelled. Partial refund of ${money(latestRefund.amount_paise)} initiated.`
          : "Selected seat(s) cancelled.",
        "success",
      );
    }
  };

  const onSettled = (next: BookingState) => {
    setCheckoutOpen(false);
    if (next === "CONFIRMED") push("Payment confirmed! Your e-ticket is ready.", "success");
    void refresh();
  };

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

  const { booking, trip, seats, all_seats, payment, refund, refunds, ticket, pnr, cancellation_preview } = view;
  const historicalSeats = all_seats && all_seats.length > 0 ? all_seats : seats;
  const seatLabels = (seats.length > 0 ? seats : historicalSeats).map((seat) => seat.label);
  const refundList = refunds && refunds.length > 0 ? refunds : refund ? [refund] : [];
  const canCancelConfirmed =
    booking.state === "CONFIRMED" && (cancellation_preview ? cancellation_preview.allowed : true);
  const canPayHold =
    (booking.state === "SEAT_HELD" || booking.state === "PAYMENT_PENDING") && Boolean(booking.idempotency_key);

  return (
    <div className="container page booking-page">
      <Link to="/bookings" className="back-link">
        <ArrowLeftIcon size={16} /> My tickets
      </Link>

      <header className="page-head">
        <div>
          <span className="eyebrow">Booking {pnr ? `· PNR ${pnr}` : ""}</span>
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
            {trip
              ? `${dateOnly(trip.departure_at)} · ${trip.operator_name} · ${trip.bus_name}${
                  trip.bus_registration ? ` (${trip.bus_registration})` : ""
                }`
              : "Departure details unavailable"}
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
                <span className="muted small">
                  Confirmed E-Ticket · {ticket.operator}
                  {ticket.bus_registration ? ` · ${ticket.bus_registration}` : ""}
                </span>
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
                {ticket.boarding_point ? (
                  <span className="stop-sub">Boarding: {ticket.boarding_point}</span>
                ) : null}
              </div>
              <div className="eticket-track">
                <span>{ticket.bus_name}</span>
                <div className="dashed-track" />
                <span className="muted small">{busTypeLabel(ticket.bus_type)}</span>
              </div>
              <div className="align-right">
                <strong>{timeOnly(ticket.arrival_at)}</strong>
                <span>{ticket.destination}</span>
                {ticket.dropping_point ? (
                  <span className="stop-sub">Drop: {ticket.dropping_point}</span>
                ) : null}
              </div>
            </div>

            <div className="eticket-grid">
              <div>
                <span className="muted small">Lead traveller</span>
                <strong>{ticket.passenger}</strong>
                {ticket.passenger_phone ? <span className="muted small">{ticket.passenger_phone}</span> : null}
              </div>
              <div>
                <span className="muted small">Confirmed seats</span>
                <strong>{ticket.seats.join(", ")}</strong>
              </div>
              <div>
                <span className="muted small">Journey date</span>
                <strong>{dateOnly(ticket.departure_at)}</strong>
              </div>
              <div>
                <span className="muted small">Total paid</span>
                <strong>{money(ticket.amount_paise)}</strong>
                {ticket.gst_paise ? (
                  <span className="muted small">incl. {money(ticket.gst_paise)} GST</span>
                ) : null}
              </div>
            </div>

            {(ticket.passengers && ticket.passengers.length > 0) || historicalSeats.length > 0 ? (
              <div className="manifest-section">
                <span className="eyebrow">Passenger &amp; seat manifest</span>
                <table className="manifest-table">
                  <thead>
                    <tr>
                      <th>Seat</th>
                      <th>Passenger</th>
                      <th>Details</th>
                      <th>Fare</th>
                      <th>Status</th>
                    </tr>
                  </thead>
                  <tbody>
                    {historicalSeats.map((st, idx) => {
                      const isReleased = Boolean(st.released_at);
                      const matchedPax =
                        ticket.passengers?.find((p) => p.seat_label === st.label) ?? ticket.passengers?.[idx];
                      const details = [
                        st.deck ? `${st.deck.charAt(0)}${st.deck.slice(1).toLowerCase()} deck` : "",
                        st.seat_type ? st.seat_type.toLowerCase() : "",
                        matchedPax?.age ? `${matchedPax.age} yrs` : "",
                        matchedPax?.gender || "",
                      ]
                        .filter(Boolean)
                        .join(" · ");
                      return (
                        <tr key={st.seat_id} className={isReleased ? "is-cancelled-row" : ""}>
                          <td>
                            <strong>{st.label}</strong>
                          </td>
                          <td>{matchedPax?.name || ticket.passenger}</td>
                          <td className="muted small">{details || "Standard berth"}</td>
                          <td>{money(st.fare_paise)}</td>
                          <td>
                            <span className={`badge ${isReleased ? "badge-danger" : "badge-success"}`}>
                              {isReleased ? "Cancelled" : "Confirmed"}
                            </span>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ) : null}

            {refundList.length > 0 ? (
              <div className="eticket-refunds">
                {refundList.map((r) => (
                  <div key={r.id} className="refund-note compact">
                    <strong>
                      Partial refund {r.status.toLowerCase()} · {money(r.amount_paise)}
                    </strong>
                    <p>
                      {r.reason}
                      {r.gateway_refund_id ? ` · Ref: ${r.gateway_refund_id}` : ""}
                    </p>
                  </div>
                ))}
              </div>
            ) : null}

            <div className="barcode" aria-hidden="true" />
            <div className="eticket-foot">
              <span className="muted small">
                <ShieldIcon size={13} /> Carry a valid government ID with this PNR at boarding.
                {ticket.gateway_payment_id ? ` · Paid ref ${ticket.gateway_payment_id}` : ""}
              </span>
              <span className="muted small">Issued {new Date(ticket.issued_at).toLocaleString("en-IN")}</span>
            </div>
          </article>

          <div className="ticket-actions">
            <button type="button" className="btn btn-primary" onClick={() => window.print()}>
              <PrintIcon size={16} /> Print / save PDF
            </button>
            {canCancelConfirmed ? (
              <button type="button" className="btn btn-danger-outline" onClick={() => setCancelOpen(true)}>
                <XIcon size={16} /> Cancel {seats.length > 1 ? "ticket / seats" : "ticket"}
              </button>
            ) : null}
            {trip ? (
              <Link to={`/trips/${trip.id}`} className="btn btn-ghost">
                Book more seats <ArrowRightIcon size={15} />
              </Link>
            ) : null}
          </div>
        </div>
      ) : (
        <div className="status-panel card">
          <div className="status-panel-head">
            <div>
              <span className="eyebrow">Current state {pnr ? `· PNR ${pnr}` : ""}</span>
              <h2>{bookingLabel(booking.state)}</h2>
            </div>
            <span className={`badge badge-${bookingTone(booking.state)}`}>{booking.state}</span>
          </div>

          <div className="status-grid">
            <div>
              <span className="muted small">
                {booking.state === "CANCELLED" || booking.state === "EXPIRED" || booking.state === "FAILED"
                  ? "Seats (released)"
                  : "Seats"}
              </span>
              <strong>
                {seatLabels.length > 0 ? seatLabels.join(", ") : `${booking.seat_count} seat(s)`}
              </strong>
            </div>
            <div>
              <span className="muted small">
                {booking.state === "WAITING" || booking.state === "QUEUED" ? "Estimated fare" : "Booking amount"}
              </span>
              <strong>{money(payment?.amount_paise || booking.amount_paise)}</strong>
            </div>
            <div>
              <span className="muted small">Queue token</span>
              <strong>#{booking.queue_token}</strong>
            </div>
            <div>
              <span className="muted small">Payment</span>
              <strong>
                {payment
                  ? `${payment.status}${payment.gateway_payment_id ? ` (${payment.gateway_payment_id})` : ""}`
                  : "not started"}
              </strong>
            </div>
            {booking.boarding_point ? (
              <div>
                <span className="muted small">Boarding → Drop</span>
                <strong>
                  {booking.boarding_point}
                  {booking.dropping_point ? ` → ${booking.dropping_point}` : ""}
                </strong>
              </div>
            ) : null}
            {booking.request_timestamp ? (
              <div>
                <span className="muted small">
                  {booking.lb_timestamp_ns ? "LB NTP timestamp" : "Request timestamp"}
                </span>
                <strong>
                  {new Date(booking.request_timestamp).toISOString().replace("T", " ").replace("Z", " UTC")}
                </strong>
              </div>
            ) : null}
          </div>

          {booking.state === "SEAT_HELD" || booking.state === "PAYMENT_PENDING" ? (
            <p className="muted">
              <ClockIcon size={14} /> These seats are held while payment is in progress. Complete checkout before
              the hold timer expires.
            </p>
          ) : null}

          {booking.cancellation_reason ? (
            <p className="muted small">Cancellation note: {booking.cancellation_reason}</p>
          ) : null}

          {refundList.map((r) => (
            <div key={r.id} className="refund-note">
              <strong>
                Refund {r.status.toLowerCase()} · {money(r.amount_paise)}
              </strong>
              <p>
                {r.reason}
                {r.gateway_refund_id ? ` · Gateway ref: ${r.gateway_refund_id}` : ""}
              </p>
            </div>
          ))}

          {booking.failure_code && !booking.cancellation_reason ? (
            <p className="muted small">Reason code: {booking.failure_code}</p>
          ) : null}

          <div className="status-actions">
            {canPayHold ? (
              <button type="button" className="btn btn-primary" onClick={() => setCheckoutOpen(true)}>
                <LockIcon size={16} /> Pay {money(booking.amount_paise)}
              </button>
            ) : null}
            {trip ? (
              <Link to={`/trips/${trip.id}`} className="btn btn-ghost">
                {booking.state === "CANCELLED" ? "Rebook on this bus" : "Back to departure"}{" "}
                <ArrowRightIcon size={16} />
              </Link>
            ) : null}
          </div>
        </div>
      )}

      {cancelOpen && view.booking.state === "CONFIRMED" ? (
        <CancelBookingModal
          view={view}
          onClose={() => setCancelOpen(false)}
          onCancelled={onCancelled}
        />
      ) : null}

      {checkoutOpen && booking.idempotency_key ? (
        <CheckoutModal
          bookingId={booking.id}
          idempotencyKey={booking.idempotency_key}
          holdExpiresAt={booking.hold_expires_at}
          onClose={() => setCheckoutOpen(false)}
          onSettled={onSettled}
        />
      ) : null}
    </div>
  );
}
