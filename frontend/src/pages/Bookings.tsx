import { useCallback, useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { CancelBookingModal } from "../components/CancelBookingModal";
import { ArrowRightIcon, TicketIcon } from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { useAuth } from "../lib/auth";
import { useToast } from "../lib/toast";
import { bookingLabel, bookingTone, dateOnly, money, timeOnly } from "../lib/format";
import type { BookingView } from "../lib/types";

type TabFilter = "all" | "active" | "confirmed" | "cancelled";

export function BookingsPage() {
  const { user, ready, openAuth } = useAuth();
  const { push } = useToast();
  const [views, setViews] = useState<BookingView[]>([]);
  const [tab, setTab] = useState<TabFilter>("all");
  const [cancellingView, setCancellingView] = useState<BookingView | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const loadBookings = useCallback(() => {
    if (!ready) return;
    if (!user) {
      setViews([]);
      setLoading(false);
      return;
    }
    setLoading(true);
    setError("");
    api
      .listBookings()
      .then((res) => setViews(res.bookings))
      .catch((err: unknown) => {
        setError(err instanceof ApiError ? err.message : "Could not load your bookings.");
      })
      .finally(() => setLoading(false));
  }, [ready, user]);

  useEffect(() => {
    loadBookings();
  }, [loadBookings]);

  const filtered = useMemo(() => {
    return views.filter((v) => {
      const s = v.booking.state;
      if (tab === "confirmed") return s === "CONFIRMED";
      if (tab === "active")
        return s === "CONFIRMED" || s === "SEAT_HELD" || s === "PAYMENT_PENDING" || s === "WAITING" || s === "QUEUED";
      if (tab === "cancelled") return s === "CANCELLED" || Boolean(v.refund) || (v.booking.refunded_paise ?? 0) > 0;
      return true;
    });
  }, [views, tab]);

  const counts = useMemo(() => {
    let active = 0;
    let confirmed = 0;
    let cancelled = 0;
    for (const v of views) {
      const s = v.booking.state;
      if (s === "CONFIRMED") confirmed++;
      if (s === "CONFIRMED" || s === "SEAT_HELD" || s === "PAYMENT_PENDING" || s === "WAITING" || s === "QUEUED") {
        active++;
      }
      if (s === "CANCELLED" || Boolean(v.refund) || (v.booking.refunded_paise ?? 0) > 0) cancelled++;
    }
    return { all: views.length, active, confirmed, cancelled };
  }, [views]);

  const onCancelled = (updated: BookingView) => {
    setCancellingView(null);
    setViews((prev) => prev.map((item) => (item.booking.id === updated.booking.id ? updated : item)));
    const latestRefund = updated.refunds?.[0] ?? updated.refund;
    push(
      latestRefund
        ? `Cancelled! Refund of ${money(latestRefund.amount_paise)} (${latestRefund.status.toLowerCase()}) initiated.`
        : "Booking cancelled and seats released.",
      "success",
    );
  };

  if (ready && !user) {
    return (
      <div className="container page">
        <div className="empty-state">
          <TicketIcon size={34} />
          <h1>Your tickets live here</h1>
          <p className="muted">Sign in to see your holds, confirmed e-tickets, and refunds.</p>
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
          <p className="muted">View e-tickets, manage cancellations, and track instant refunds.</p>
        </div>
        <Link to="/trips" className="btn btn-ghost">
          Book another seat <ArrowRightIcon size={16} />
        </Link>
      </header>

      {views.length > 0 ? (
        <div className="filter-tabs" role="tablist" aria-label="Filter bookings">
          <button
            type="button"
            className={`filter-tab ${tab === "all" ? "is-active" : ""}`}
            onClick={() => setTab("all")}
          >
            All <span>{counts.all}</span>
          </button>
          <button
            type="button"
            className={`filter-tab ${tab === "active" ? "is-active" : ""}`}
            onClick={() => setTab("active")}
          >
            Upcoming &amp; Active <span>{counts.active}</span>
          </button>
          <button
            type="button"
            className={`filter-tab ${tab === "confirmed" ? "is-active" : ""}`}
            onClick={() => setTab("confirmed")}
          >
            Confirmed <span>{counts.confirmed}</span>
          </button>
          <button
            type="button"
            className={`filter-tab ${tab === "cancelled" ? "is-active" : ""}`}
            onClick={() => setTab("cancelled")}
          >
            Cancelled &amp; Refunded <span>{counts.cancelled}</span>
          </button>
        </div>
      ) : null}

      {error ? <div className="form-error">{error}</div> : null}

      {loading ? (
        <div className="booking-list">
          {Array.from({ length: 2 }).map((_, index) => (
            <div key={index} className="booking-row skeleton tall" />
          ))}
        </div>
      ) : filtered.length === 0 ? (
        <div className="empty-state">
          <TicketIcon size={34} />
          <h2>{views.length === 0 ? "No bookings yet" : "No bookings in this tab"}</h2>
          <p className="muted">
            {views.length === 0
              ? "Join a sale and your queue position and confirmed e-ticket will appear here."
              : "Switch tabs above to view your other bookings."}
          </p>
          <Link to="/trips" className="btn btn-primary">
            Find a bus
          </Link>
        </div>
      ) : (
        <div className="booking-list">
          {filtered.map((view) => {
            const trip = view.trip;
            const liveLabels = view.seats.map((seat) => seat.label);
            const allLabels = (view.all_seats ?? []).map((seat) => seat.label);
            const shownLabels = liveLabels.length > 0 ? liveLabels : allLabels;
            const fareAmount = view.payment?.amount_paise || view.booking.amount_paise;
            const refundedPaise = view.booking.refunded_paise || view.refund?.amount_paise || 0;
            const canCancel =
              view.booking.state === "CONFIRMED" &&
              (view.cancellation_preview ? view.cancellation_preview.allowed : true);

            return (
              <article className="booking-row" key={view.booking.id}>
                <div className="booking-row-main">
                  <div className="booking-route">
                    <strong>
                      {trip ? trip.origin_city : "Trip"} <ArrowRightIcon size={16} />{" "}
                      {trip ? trip.destination_city : ""}
                      {view.pnr ? <span className="pnr-pill">{view.pnr}</span> : null}
                    </strong>
                    <span className="muted small">
                      {trip ? `${trip.operator_name} · ${trip.bus_name}` : "Departure details unavailable"}
                      {view.booking.boarding_point ? ` · Board: ${view.booking.boarding_point}` : ""}
                    </span>
                  </div>
                  <div className="booking-meta">
                    <span>
                      {trip ? dateOnly(trip.departure_at) : "—"} ·{" "}
                      {trip ? timeOnly(trip.departure_at) : "—"}
                    </span>
                    <span className={shownLabels.length > 0 ? "" : "muted"}>
                      {shownLabels.length > 0
                        ? `Seats ${shownLabels.join(", ")}${liveLabels.length === 0 ? " (released)" : ""}`
                        : `${view.booking.seat_count} seat${view.booking.seat_count === 1 ? "" : "s"} requested`}
                    </span>
                  </div>
                </div>
                <div className="booking-row-side">
                  <span className={`badge badge-${bookingTone(view.booking.state)}`}>
                    {bookingLabel(view.booking.state)}
                  </span>
                  <div className="booking-amount">
                    <strong>{money(fareAmount)}</strong>
                    {refundedPaise > 0 ? (
                      <span className="refund-tag">Refunded {money(refundedPaise)}</span>
                    ) : view.booking.state === "CONFIRMED" ? (
                      <span className="muted small">paid</span>
                    ) : view.booking.state === "WAITING" || view.booking.state === "QUEUED" ? (
                      <span className="muted small">est. fare</span>
                    ) : null}
                  </div>
                  <div className="row-actions">
                    <Link to={`/bookings/${view.booking.id}`} className="btn btn-ghost btn-sm">
                      {view.booking.state === "CONFIRMED" ? "E-ticket" : "Details"}
                    </Link>
                    {canCancel ? (
                      <button
                        type="button"
                        className="btn btn-danger-outline btn-sm"
                        onClick={() => setCancellingView(view)}
                      >
                        Cancel
                      </button>
                    ) : null}
                  </div>
                </div>
              </article>
            );
          })}
        </div>
      )}

      {cancellingView ? (
        <CancelBookingModal
          view={cancellingView}
          onClose={() => setCancellingView(null)}
          onCancelled={onCancelled}
        />
      ) : null}
    </div>
  );
}
