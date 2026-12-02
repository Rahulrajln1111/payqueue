import { useCallback, useEffect, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { CheckoutModal } from "../components/CheckoutModal";
import { SeatMap } from "../components/SeatMap";
import {
  AlertIcon,
  ArrowLeftIcon,
  ArrowRightIcon,
  CheckIcon,
  ClockIcon,
  LockIcon,
  SeatIcon,
  UsersIcon,
} from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { useAuth } from "../lib/auth";
import { useToast } from "../lib/toast";
import { useTripStream } from "../lib/useTripStream";
import {
  bookingLabel,
  busTypeLabel,
  clock,
  dateOnly,
  dateTime,
  duration,
  money,
  remainingSeconds,
  timeOnly,
  tripLabel,
  waitTime,
} from "../lib/format";
import type { BookingState, QueueStatus, Seat, Trip } from "../lib/types";

function terminalMessage(state: BookingState | ""): string {
  switch (state) {
    case "FAILED":
      return "The payment was declined or abandoned, so the seats were released and the next rider in line was promoted. You can join the queue again at the back of the line.";
    case "EXPIRED":
      return "The hold expired before payment completed. The seats went back into inventory and the next rider was promoted.";
    case "SOLD_OUT":
      return "Every seat on this departure has been paid for. This sale is complete.";
    case "CANCELLED":
      return "You left the queue, so your seats were released.";
    default:
      return "";
  }
}

export function TripPage() {
  const { tripId } = useParams<{ tripId: string }>();
  const id = tripId ?? "";
  const { user, token, ready, openAuth } = useAuth();
  const { push } = useToast();

  const [trip, setTrip] = useState<Trip | null>(null);
  const [seats, setSeats] = useState<Seat[]>([]);
  const [queue, setQueue] = useState<QueueStatus | null>(null);
  const [selected, setSelected] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);
  const [joining, setJoining] = useState(false);
  const [checkoutOpen, setCheckoutOpen] = useState(false);
  const [remaining, setRemaining] = useState(0);
  const [error, setError] = useState("");

  const loadTrip = useCallback(async () => {
    try {
      const res = await api.getTrip(id);
      setTrip(res.trip);
      setSeats(res.seats);
      setNotFound(false);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) setNotFound(true);
    } finally {
      setLoading(false);
    }
  }, [id]);

  const loadQueue = useCallback(async () => {
    if (!token) {
      setQueue(null);
      return;
    }
    try {
      const res = await api.queueMe(id);
      setQueue(res.queue);
    } catch {
      /* the stream and polling will retry */
    }
  }, [id, token]);

  useEffect(() => {
    void loadTrip();
  }, [loadTrip]);

  useEffect(() => {
    if (ready) void loadQueue();
  }, [ready, loadQueue]);

  useTripStream(id, token, {
    onQueue: (next) => setQueue(next),
    onTrip: () => {
      void loadTrip();
    },
  });

  useEffect(() => {
    const timer = window.setInterval(() => void loadTrip(), 7000);
    return () => window.clearInterval(timer);
  }, [loadTrip]);

  useEffect(() => {
    const update = () => setRemaining(remainingSeconds(queue?.hold_expires_at));
    update();
    const timer = window.setInterval(update, 1000);
    return () => window.clearInterval(timer);
  }, [queue?.hold_expires_at]);

  const onSettled = useCallback(
    (next: BookingState) => {
      setCheckoutOpen(false);
      if (next === "CONFIRMED") push("Payment confirmed. Your e-ticket is ready.", "success");
      else if (next === "FAILED")
        push("Payment failed. The seats were released and the next rider was promoted.", "error");
      else if (next === "EXPIRED") push("The hold expired before the payment completed.", "error");
      void loadQueue();
      void loadTrip();
    },
    [loadQueue, loadTrip, push],
  );

  const maxSeats = Math.min(trip?.max_seats_per_user ?? 4, user?.max_seats_per_booking ?? 4);
  const state: BookingState | "" = queue?.state ?? "";
  const waiting = state === "WAITING" || state === "QUEUED";
  const holding = state === "SEAT_HELD" || state === "PAYMENT_PENDING";
  const confirmed = state === "CONFIRMED";
  const terminal =
    state === "FAILED" || state === "EXPIRED" || state === "SOLD_OUT" || state === "CANCELLED";
  const active = waiting || holding || confirmed;
  const canPick = !active;

  const selectedSeats = seats.filter((seat) => selected.includes(seat.id));
  const total = selectedSeats.reduce((sum, seat) => sum + seat.fare_paise, 0);
  const heldSeats = queue?.seats ?? [];
  const holdPercent =
    trip && trip.hold_ttl_seconds > 0
      ? Math.max(0, Math.min(100, (remaining / trip.hold_ttl_seconds) * 100))
      : 0;
  const slotPercent =
    queue && queue.seat_capacity > 0
      ? Math.max(0, Math.min(100, (queue.admitted_slots / queue.seat_capacity) * 100))
      : 0;

  const toggleSeat = (seat: Seat) => {
    if (!canPick) return;
    setError("");
    setSelected((previous) => {
      if (previous.includes(seat.id)) return previous.filter((value) => value !== seat.id);
      if (previous.length >= maxSeats) {
        push(`You can select up to ${maxSeats} seats on this departure.`, "error");
        return previous;
      }
      return [...previous, seat.id];
    });
  };

  const join = async () => {
    if (!user) {
      openAuth();
      return;
    }
    setJoining(true);
    setError("");
    try {
      const res = await api.joinQueue(id, selected, Math.max(1, selected.length));
      setQueue(res.queue);
      setSelected([]);
      push(
        res.queue.state === "SEAT_HELD"
          ? "Seats held. Complete the payment before the hold timer ends."
          : "You are in line. We will keep your place.",
        "success",
      );
      void loadTrip();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not join the queue.");
      void loadQueue();
    } finally {
      setJoining(false);
    }
  };

  const leave = async () => {
    if (!window.confirm("Leave the queue and release any seats held for you?")) return;
    try {
      await api.leaveQueue(id);
      push("You left the queue.", "info");
      setSelected([]);
      await loadQueue();
      await loadTrip();
    } catch (err) {
      push(err instanceof ApiError ? err.message : "Could not leave the queue.", "error");
    }
  };

  if (loading) {
    return (
      <div className="container page">
        <div className="skeleton-card" />
      </div>
    );
  }

  if (notFound || !trip) {
    return (
      <div className="container page">
        <div className="empty-state">
          <h2>Departure not found</h2>
          <p className="muted">This trip may have been removed by the operator.</p>
          <Link to="/trips" className="btn btn-primary">
            Browse departures
          </Link>
        </div>
      </div>
    );
  }

  const soldOut = trip.status === "COMPLETE" || trip.status === "CLOSED";
  const statusBadge =
    trip.status === "OPEN" ? "badge-success" : trip.status === "COMPLETE" ? "badge-danger" : "badge-neutral";

  return (
    <div className="container page trip-page">
      <Link to={`/trips?from=${encodeURIComponent(trip.origin_city)}&to=${encodeURIComponent(trip.destination_city)}`} className="back-link">
        <ArrowLeftIcon size={16} /> All departures
      </Link>

      <header className="trip-header">
        <div className="trip-header-main">
          <span className="eyebrow">{dateOnly(trip.departure_at)}</span>
          <h1>
            {trip.origin_city} <ArrowRightIcon size={22} /> {trip.destination_city}
          </h1>
          <p className="muted">
            {trip.operator_name} · {trip.bus_name} · {busTypeLabel(trip.bus_type)} · {trip.distance_km} km
          </p>
        </div>
        <div className="trip-header-meta">
          <div className="time-block">
            <strong>{timeOnly(trip.departure_at)}</strong>
            <span className="muted small">
              <ClockIcon size={13} /> {duration(trip.duration_minutes)} · arrives {timeOnly(trip.arrival_at)}
            </span>
          </div>
          <span className={`badge ${statusBadge}`}>{tripLabel(trip.status)}</span>
        </div>
      </header>

      <div className="trip-layout">
        <section className="card seat-section">
          <div className="card-head">
            <div>
              <h2>{canPick ? "Choose your seats" : "Seat map"}</h2>
              <p className="muted small">
                Hover a seat for its fare. Held seats are mid-checkout; sold seats are gone for good.
              </p>
            </div>
            <div className="seat-stats">
              <span>
                <strong>{trip.available_seats}</strong> available
              </span>
              <span>
                <strong>{trip.held_seats}</strong> held
              </span>
              <span>
                <strong>{trip.sold_seats}</strong> sold
              </span>
            </div>
          </div>

          <SeatMap
            seats={seats}
            selected={selected}
            onToggle={toggleSeat}
            maxSelectable={maxSeats}
            disabled={!canPick || soldOut}
          />

          <div className="seat-section-foot">
            <span>
              <SeatIcon size={15} /> Maximum {maxSeats} seats per rider
            </span>
            <span>
              <LockIcon size={15} /> Seats are compare-and-set locked in PostgreSQL
            </span>
          </div>
        </section>

        <aside className="booking-panel">
          <div className="panel-card">
            <div className="panel-head">
              <div>
                <span className="eyebrow">Your fare</span>
                <div className="price">
                  {money(holding ? queue?.amount_paise ?? 0 : total)}
                  {!holding && selected.length === 0 ? <span>select seats</span> : null}
                </div>
              </div>
              <span
                className={`badge ${
                  holding ? "badge-warn" : confirmed ? "badge-success" : active ? "badge-info" : "badge-neutral"
                }`}
              >
                {bookingLabel(state)}
              </span>
            </div>

            {error ? <div className="form-error">{error}</div> : null}

            {confirmed ? (
              <div className="state-block">
                <div className="state-icon success">
                  <CheckIcon size={22} />
                </div>
                <h3>Seats confirmed</h3>
                <p className="muted small">Your e-ticket has the PNR and boarding details.</p>
                <div className="seat-chips">
                  {heldSeats.map((seat) => (
                    <span key={seat.seat_id} className="seat-chip">
                      {seat.label}
                      <em>{money(seat.fare_paise)}</em>
                    </span>
                  ))}
                </div>
                <Link to={`/bookings/${queue?.booking_id ?? ""}`} className="btn btn-primary btn-block">
                  View e-ticket <ArrowRightIcon size={16} />
                </Link>
              </div>
            ) : holding ? (
              <div className="state-block">
                <div className="hold-timer">
                  <span className="eyebrow">Payment window</span>
                  <strong className={remaining <= 0 ? "is-expired" : ""}>
                    {remaining > 0 ? clock(remaining) : "Expired"}
                  </strong>
                  <div className="hold-bar">
                    <span style={{ width: `${holdPercent}%` }} />
                  </div>
                </div>
                <div className="seat-chips">
                  {heldSeats.map((seat) => (
                    <span key={seat.seat_id} className="seat-chip">
                      {seat.label}
                      <em>{money(seat.fare_paise)}</em>
                    </span>
                  ))}
                </div>
                <div className="fare-line">
                  <span>{heldSeats.length} seat{heldSeats.length === 1 ? "" : "s"} held</span>
                  <strong>{money(queue?.amount_paise ?? 0)}</strong>
                </div>
                {queue?.request_timestamp && queue?.lb_timestamp_ns ? (
                  <p className="muted small">
                    LB NTP stamp: {new Date(queue.request_timestamp).toISOString().replace("T", " ").replace("Z", " UTC")}
                  </p>
                ) : null}
                {remaining > 0 ? (
                  <button type="button" className="btn btn-primary btn-block" onClick={() => setCheckoutOpen(true)}>
                    <LockIcon size={16} /> Pay {money(queue?.amount_paise ?? 0)}
                  </button>
                ) : (
                  <div className="form-error">Hold expired. These seats are being released.</div>
                )}
                <button type="button" className="link-btn centered" onClick={() => void leave()}>
                  Release seats and leave
                </button>
              </div>
            ) : waiting ? (
              <div className="state-block">
                <span className="eyebrow">Waiting room</span>
                <div className="queue-big">
                  {queue && queue.position > 0 ? `#${queue.position}` : "Queued"}
                </div>
                <p className="muted small">
                  {queue?.waiting_ahead ?? 0} riders ahead · {queue?.waiting_total ?? 0} in line
                </p>
                {queue?.request_timestamp && queue?.lb_timestamp_ns ? (
                  <p className="muted small">
                    LB NTP stamp: {new Date(queue.request_timestamp).toISOString().replace("T", " ").replace("Z", " UTC")}
                  </p>
                ) : null}
                {trip.status === "SCHEDULED" ? (
                  <div className="sale-note">
                    <ClockIcon size={15} />
                    Sale opens {dateTime(trip.sale_open_at)}
                  </div>
                ) : null}
                <div className="queue-bar">
                  <span style={{ width: `${slotPercent}%` }} />
                </div>
                <div className="mini-stats">
                  <div>
                    <span>Estimated wait</span>
                    <strong>{waitTime(queue?.eta_seconds ?? 0)}</strong>
                  </div>
                  <div>
                    <span>Checkouts live</span>
                    <strong>{queue?.admitted_slots ?? 0}</strong>
                  </div>
                  <div>
                    <span>Seats left</span>
                    <strong>{trip.available_seats}</strong>
                  </div>
                </div>
                <p className="muted small">
                  You are promoted automatically when a held seat is released. Keep this page open — the
                  position updates live.
                </p>
                <button type="button" className="btn btn-ghost btn-block" onClick={() => void leave()}>
                  Leave queue
                </button>
              </div>
            ) : terminal ? (
              <div className="state-block">
                <div className="state-icon warn">
                  <AlertIcon size={22} />
                </div>
                <h3>{bookingLabel(state)}</h3>
                <p className="muted small">{terminalMessage(state)}</p>
                {state !== "SOLD_OUT" && selectedSeats.length > 0 ? (
                  <div className="seat-chips">
                    {selectedSeats.map((seat) => (
                      <span key={seat.id} className="seat-chip">
                        {seat.label}
                        <em>{money(seat.fare_paise)}</em>
                      </span>
                    ))}
                  </div>
                ) : null}
                {state !== "SOLD_OUT" && !soldOut ? (
                  <button type="button" className="btn btn-primary btn-block" onClick={() => void join()} disabled={joining}>
                    {joining
                      ? "Joining…"
                      : selectedSeats.length > 0
                        ? `Rejoin queue · ${selectedSeats.length} seat${selectedSeats.length === 1 ? "" : "s"}`
                        : "Rejoin the queue"}
                  </button>
                ) : null}
                {queue?.booking_id ? (
                  <Link to={`/bookings/${queue.booking_id}`} className="link-btn centered">
                    View booking details
                  </Link>
                ) : null}
                <Link to="/trips" className="link-btn centered">
                  Browse other departures
                </Link>
              </div>
            ) : (
              <div className="state-block">
                {selectedSeats.length === 0 ? (
                  <p className="muted">
                    Pick up to {maxSeats} seats on the map. If someone takes them while you wait, we hold the
                    best available seats instead.
                  </p>
                ) : (
                  <div className="seat-chips">
                    {selectedSeats.map((seat) => (
                      <span key={seat.id} className="seat-chip">
                        {seat.label}
                        <em>{money(seat.fare_paise)}</em>
                      </span>
                    ))}
                  </div>
                )}
                <div className="fare-lines">
                  <div>
                    <span>Seats</span>
                    <span>{selected.length || "Any"}</span>
                  </div>
                  <div>
                    <span>Fare</span>
                    <strong>{money(total)}</strong>
                  </div>
                </div>
                {soldOut ? (
                  <div className="form-error">This sale is closed. Try another departure.</div>
                ) : (
                  <button type="button" className="btn btn-primary btn-block" onClick={() => void join()} disabled={joining}>
                    {joining
                      ? "Joining…"
                      : trip.status === "SCHEDULED"
                        ? "Join waiting room"
                        : selected.length > 0
                          ? `Join queue · ${selected.length} seat${selected.length === 1 ? "" : "s"}`
                          : "Join queue · any seat"}
                  </button>
                )}
                <p className="muted small">
                  <UsersIcon size={13} /> One active place per rider. Strict order by arrival — no priority
                  lanes.
                </p>
              </div>
            )}
          </div>

          <div className="panel-note">
            <ShieldNote />
          </div>
        </aside>
      </div>

      {checkoutOpen && queue?.booking_id && queue.idempotency_key ? (
        <CheckoutModal
          bookingId={queue.booking_id}
          idempotencyKey={queue.idempotency_key}
          holdExpiresAt={queue.hold_expires_at}
          onClose={() => setCheckoutOpen(false)}
          onSettled={onSettled}
        />
      ) : null}
    </div>
  );
}

function ShieldNote() {
  return (
    <p className="small muted">
      <LockIcon size={14} /> Payment is confirmed by a signed gateway webhook. If the bank captures after
      your hold expires, the charge is refunded automatically — the seat is never double-sold.
    </p>
  );
}
