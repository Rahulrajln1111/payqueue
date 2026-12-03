import { useCallback, useEffect, useMemo, useState } from "react";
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
  TicketIcon,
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
import type { BookingState, Passenger, QueueStatus, Seat, Trip } from "../lib/types";

function terminalMessage(state: BookingState | ""): string {
  switch (state) {
    case "FAILED":
      return "The payment was declined or abandoned, so the seats were released and the next rider in line was promoted. You can select seats and rejoin below.";
    case "EXPIRED":
      return "The hold expired before payment completed. The seats went back into inventory and the next rider was promoted.";
    case "SOLD_OUT":
      return "Every seat on this departure has been paid for. If a rider cancels before departure, seats reopen automatically.";
    case "CANCELLED":
      return "Your previous booking or queue slot was cancelled and the seats were released.";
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
  const [boardingPoint, setBoardingPoint] = useState("");
  const [droppingPoint, setDroppingPoint] = useState("");
  const [passengers, setPassengers] = useState<Passenger[]>([]);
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
      /* stream & polling retry */
    }
  }, [id, token]);

  useEffect(() => {
    void loadTrip();
  }, [loadTrip]);

  useEffect(() => {
    if (ready) void loadQueue();
  }, [ready, loadQueue]);

  useEffect(() => {
    if (!trip) return;
    if (!boardingPoint && trip.boarding_points && trip.boarding_points.length > 0) {
      setBoardingPoint(trip.boarding_points[0]);
    }
    if (!droppingPoint && trip.dropping_points && trip.dropping_points.length > 0) {
      setDroppingPoint(trip.dropping_points[0]);
    }
  }, [trip, boardingPoint, droppingPoint]);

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

  const selectedSeats = useMemo(
    () => seats.filter((seat) => selected.includes(seat.id)),
    [seats, selected],
  );

  // Keep passenger rows synced with selected seat count, preserving typed names/ages.
  useEffect(() => {
    const count = selectedSeats.length;
    setPassengers((prev) => {
      const next: Passenger[] = [];
      for (let i = 0; i < count; i++) {
        const existing = prev[i];
        next.push({
          name: existing?.name ?? (i === 0 && user?.full_name ? user.full_name : ""),
          age: existing?.age ?? undefined,
          gender: existing?.gender ?? "",
          seat_label: selectedSeats[i]?.label,
        });
      }
      return next;
    });
  }, [selectedSeats, user?.full_name]);

  const onSettled = useCallback(
    (next: BookingState) => {
      setCheckoutOpen(false);
      if (next === "CONFIRMED") push("Payment confirmed! Your e-ticket & PNR are ready.", "success");
      else if (next === "FAILED")
        push("Payment failed. The seats were released and the next rider was promoted.", "error");
      else if (next === "EXPIRED") push("The hold expired before the payment completed.", "error");
      void loadQueue();
      void loadTrip();
    },
    [loadQueue, loadTrip, push],
  );

  const perBookingLimit = Math.min(trip?.max_seats_per_user ?? 6, user?.max_seats_per_booking ?? 6);
  const maxSeats =
    queue?.remaining_allowance !== undefined
      ? Math.min(perBookingLimit, queue.remaining_allowance)
      : perBookingLimit;

  const state: BookingState | "" = queue?.state ?? "";
  const waiting = state === "WAITING" || state === "QUEUED";
  const holding = state === "SEAT_HELD" || state === "PAYMENT_PENDING";
  const confirmedBookings = queue?.confirmed_bookings ?? [];
  const hasConfirmed = confirmedBookings.length > 0;
  const terminal =
    !hasConfirmed &&
    (state === "FAILED" || state === "EXPIRED" || state === "SOLD_OUT" || state === "CANCELLED");

  const soldOut = trip?.status === "COMPLETE" || trip?.status === "CLOSED";
  const activeInQueue = waiting || holding;
  const canPick = !activeInQueue && !soldOut && maxSeats > 0;

  const selectedTotal = selectedSeats.reduce((sum, seat) => sum + seat.fare_paise, 0);
  const confirmedTotal = confirmedBookings.reduce((sum, b) => sum + b.amount_paise, 0);
  const heldSeats = queue?.seats ?? [];

  // Never show ₹0 after a successful payment or while waiting in the queue!
  let fareEyebrow = "Your fare";
  let displayedFare = selectedTotal;
  let showSelectHint = false;
  if (holding) {
    fareEyebrow = "Total payable";
    displayedFare = queue?.amount_paise ?? 0;
  } else if (waiting) {
    fareEyebrow = "Estimated fare";
    displayedFare = queue?.amount_paise || (queue?.seat_count ?? 1) * (trip?.base_fare_paise ?? 0);
  } else if (selectedSeats.length > 0) {
    fareEyebrow = hasConfirmed ? "New booking fare" : "Total payable";
    displayedFare = selectedTotal;
  } else if (hasConfirmed) {
    fareEyebrow = "Fare paid";
    displayedFare = confirmedTotal || (queue?.amount_paise ?? 0);
  } else {
    showSelectHint = true;
  }

  const gstIncludedPaise = Math.floor((selectedTotal * 5) / 105);
  const baseSelectedPaise = selectedTotal - gstIncludedPaise;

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
        push(`You can select up to ${maxSeats} seats in this booking.`, "error");
        return previous;
      }
      return [...previous, seat.id];
    });
  };

  const updatePassenger = (idx: number, patch: Partial<Passenger>) => {
    setPassengers((prev) => prev.map((p, i) => (i === idx ? { ...p, ...patch } : p)));
  };

  const join = async () => {
    if (!user) {
      openAuth();
      return;
    }
    setJoining(true);
    setError("");
    try {
      const preparedPassengers = passengers.map((p, i) => ({
        name: p.name.trim() || (i === 0 ? user.full_name : `Passenger ${i + 1}`),
        age: p.age && p.age > 0 ? p.age : undefined,
        gender: p.gender || undefined,
        seat_label: selectedSeats[i]?.label,
      }));
      const res = await api.joinQueue(id, selected, Math.max(1, selected.length), {
        boarding_point: boardingPoint || undefined,
        dropping_point: droppingPoint || undefined,
        passengers: preparedPassengers.length > 0 ? preparedPassengers : undefined,
      });
      setQueue(res.queue);
      setSelected([]);
      push(
        res.queue.state === "SEAT_HELD"
          ? "Seats held! Complete payment before the countdown ends."
          : "You are in the queue. Your arrival timestamp is locked.",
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
      push("You left the queue and released your hold.", "info");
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

  const statusBadge =
    trip.status === "OPEN" ? "badge-success" : trip.status === "COMPLETE" ? "badge-danger" : "badge-neutral";
  const panelBadgeState: BookingState | "" = activeInQueue
    ? state
    : selectedSeats.length > 0
      ? ""
      : hasConfirmed
        ? "CONFIRMED"
        : state;

  return (
    <div className="container page trip-page">
      <Link
        to={`/trips?from=${encodeURIComponent(trip.origin_city)}&to=${encodeURIComponent(trip.destination_city)}`}
        className="back-link"
      >
        <ArrowLeftIcon size={16} /> All departures
      </Link>

      <header className="trip-header">
        <div className="trip-header-main">
          <span className="eyebrow">{dateOnly(trip.departure_at)}</span>
          <h1>
            {trip.origin_city} <ArrowRightIcon size={22} /> {trip.destination_city}
          </h1>
          <p className="muted">
            {trip.operator_name} · {trip.bus_name} · {busTypeLabel(trip.bus_type)}
            {trip.bus_registration ? ` · ${trip.bus_registration}` : ""} · {trip.distance_km} km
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
              <h2>{canPick ? (hasConfirmed ? "Book additional seats" : "Choose your seats") : "Seat map"}</h2>
              <p className="muted small">
                Up to {perBookingLimit} seats per booking. Held seats are mid-checkout; your confirmed seats are
                highlighted in green.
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

          {trip.status === "OPEN" && trip.available_seats === 0 && trip.held_seats > 0 && !activeInQueue ? (
            <div className="sale-note" style={{ marginBottom: 14 }}>
              <ClockIcon size={15} />
              <span>
                All <strong>{trip.held_seats}</strong> unsold seats are currently in 5-minute checkouts. Click{" "}
                <strong>Join queue</strong> on the right to enter the FIFO waiting room for the next released seat!
              </span>
            </div>
          ) : null}

          <SeatMap
            seats={seats}
            selected={selected}
            ownedIds={queue?.your_seat_ids ?? []}
            requestedIds={waiting ? queue?.requested_seat_ids ?? [] : []}
            onToggle={toggleSeat}
            maxSelectable={maxSeats}
            disabled={!canPick}
          />

          <div className="seat-section-foot">
            <span>
              <SeatIcon size={15} /> Up to {perBookingLimit} seats per booking · Unlimited repeat bookings once paid
            </span>
            <span>
              <LockIcon size={15} /> Compare-and-set locked in PostgreSQL · Free cancellation slabs before departure
            </span>
          </div>
        </section>

        <aside className="booking-panel">
          <div className="panel-card">
            <div className="panel-head">
              <div>
                <span className="eyebrow">{fareEyebrow}</span>
                <div className="price">
                  {money(displayedFare)}
                  {showSelectHint ? <span>select seats</span> : null}
                </div>
              </div>
              <span
                className={`badge ${
                  holding
                    ? "badge-warn"
                    : panelBadgeState === "CONFIRMED"
                      ? "badge-success"
                      : activeInQueue
                        ? "badge-info"
                        : "badge-neutral"
                }`}
              >
                {selectedSeats.length > 0 && !activeInQueue
                  ? `${selectedSeats.length} selected`
                  : bookingLabel(panelBadgeState)}
              </span>
            </div>

            {error ? <div className="form-error">{error}</div> : null}

            {holding ? (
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
                  <span>
                    {heldSeats.length} seat{heldSeats.length === 1 ? "" : "s"} held (incl. 5% GST)
                  </span>
                  <strong>{money(queue?.amount_paise ?? 0)}</strong>
                </div>
                {queue?.request_timestamp && queue?.lb_timestamp_ns ? (
                  <p className="muted small">
                    LB NTP stamp:{" "}
                    {new Date(queue.request_timestamp).toISOString().replace("T", " ").replace("Z", " UTC")}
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
                  {queue?.waiting_ahead ?? 0} riders ahead · {queue?.waiting_total ?? 0} in line ·{" "}
                  {queue?.seat_count ?? 1} seat{(queue?.seat_count ?? 1) === 1 ? "" : "s"} requested
                </p>
                {queue?.request_timestamp && queue?.lb_timestamp_ns ? (
                  <p className="muted small">
                    LB NTP stamp:{" "}
                    {new Date(queue.request_timestamp).toISOString().replace("T", " ").replace("Z", " UTC")}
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
                  You are promoted automatically when a held seat expires, declines, or cancels. Keep this page
                  open — your position updates live.
                </p>
                <button type="button" className="btn btn-ghost btn-block" onClick={() => void leave()}>
                  Leave queue
                </button>
              </div>
            ) : (
              <div className="state-block">
                {hasConfirmed ? (
                  <div className="confirmed-summary-box">
                    <div className="confirmed-summary-head">
                      <span className="state-icon sm success">
                        <CheckIcon size={16} />
                      </span>
                      <div>
                        <strong>
                          {confirmedBookings.length} confirmed ticket{confirmedBookings.length === 1 ? "" : "s"}
                        </strong>
                        <span className="muted small block">Paid {money(confirmedTotal)}</span>
                      </div>
                    </div>
                    {confirmedBookings.map((cb) => (
                      <div key={cb.booking_id} className="confirmed-ticket-mini">
                        <div className="seat-chips">
                          {cb.seats.map((s) => (
                            <span key={s.seat_id} className="seat-chip">
                              {s.label}
                              <em>{money(s.fare_paise)}</em>
                            </span>
                          ))}
                        </div>
                        <div className="confirmed-ticket-links">
                          <span className="muted small">{money(cb.amount_paise)} paid</span>
                          <Link to={`/bookings/${cb.booking_id}`} className="text-link">
                            <TicketIcon size={14} /> E-ticket &amp; Cancel <ArrowRightIcon size={13} />
                          </Link>
                        </div>
                      </div>
                    ))}
                  </div>
                ) : null}

                {terminal && selectedSeats.length === 0 ? (
                  <div className="terminal-banner">
                    <AlertIcon size={16} />
                    <div>
                      <strong>{bookingLabel(state)}</strong>
                      <p className="muted small">{terminalMessage(state)}</p>
                      {queue?.booking_id ? (
                        <Link to={`/bookings/${queue.booking_id}`} className="link-btn">
                          View booking record
                        </Link>
                      ) : null}
                    </div>
                  </div>
                ) : null}

                {soldOut ? (
                  <div className="form-error">
                    Every seat on this departure is currently sold out. Try another departure or check back for
                    cancellations.
                  </div>
                ) : (
                  <>
                    {selectedSeats.length === 0 ? (
                      <p className="muted small">
                        {hasConfirmed
                          ? `Travelling with more people? Pick up to ${maxSeats} additional seat${
                              maxSeats === 1 ? "" : "s"
                            } on the map to create another booking.`
                          : `Pick up to ${maxSeats} seats on the map. If someone takes them while you wait in a surge, we hold the best available seats automatically.`}
                      </p>
                    ) : (
                      <>
                        <div className="seat-chips">
                          {selectedSeats.map((seat) => (
                            <span key={seat.id} className="seat-chip">
                              {seat.label}
                              <em>{money(seat.fare_paise)}</em>
                            </span>
                          ))}
                        </div>

                        {trip.boarding_points && trip.boarding_points.length > 0 ? (
                          <div className="stops-grid">
                            <label className="field compact-field">
                              <span>Boarding point</span>
                              <select
                                value={boardingPoint}
                                onChange={(e) => setBoardingPoint(e.target.value)}
                              >
                                {trip.boarding_points.map((bp) => (
                                  <option key={bp} value={bp}>
                                    {bp}
                                  </option>
                                ))}
                              </select>
                            </label>
                            <label className="field compact-field">
                              <span>Dropping point</span>
                              <select
                                value={droppingPoint}
                                onChange={(e) => setDroppingPoint(e.target.value)}
                              >
                                {(trip.dropping_points ?? []).map((dp) => (
                                  <option key={dp} value={dp}>
                                    {dp}
                                  </option>
                                ))}
                              </select>
                            </label>
                          </div>
                        ) : null}

                        <div className="passenger-box">
                          <span className="eyebrow">Passenger details</span>
                          {selectedSeats.map((seat, idx) => (
                            <div key={seat.id} className="passenger-row">
                              <span className="passenger-seat-tag">{seat.label}</span>
                              <input
                                type="text"
                                placeholder={`Passenger ${idx + 1} name`}
                                value={passengers[idx]?.name ?? ""}
                                onChange={(e) => updatePassenger(idx, { name: e.target.value })}
                              />
                              <input
                                type="number"
                                className="age-input"
                                min={1}
                                max={110}
                                placeholder="Age"
                                value={passengers[idx]?.age ?? ""}
                                onChange={(e) =>
                                  updatePassenger(idx, {
                                    age: e.target.value ? Number(e.target.value) : undefined,
                                  })
                                }
                              />
                              <select
                                className="gender-select"
                                value={passengers[idx]?.gender ?? ""}
                                onChange={(e) => updatePassenger(idx, { gender: e.target.value })}
                              >
                                <option value="">Gender</option>
                                <option value="M">M</option>
                                <option value="F">F</option>
                                <option value="O">O</option>
                              </select>
                            </div>
                          ))}
                        </div>

                        <div className="fare-lines">
                          <div>
                            <span>Base fare ({selectedSeats.length} seat{selectedSeats.length === 1 ? "" : "s"})</span>
                            <span>{money(baseSelectedPaise)}</span>
                          </div>
                          <div>
                            <span>GST (5% incl.)</span>
                            <span>{money(gstIncludedPaise)}</span>
                          </div>
                          <div>
                            <span>Total payable</span>
                            <strong>{money(selectedTotal)}</strong>
                          </div>
                        </div>
                      </>
                    )}

                    <button
                      type="button"
                      className="btn btn-primary btn-block"
                      onClick={() => void join()}
                      disabled={joining}
                    >
                      {joining
                        ? "Reserving…"
                        : trip.status === "SCHEDULED"
                          ? "Join waiting room"
                          : selectedSeats.length > 0
                            ? `Continue · ${selectedSeats.length} seat${selectedSeats.length === 1 ? "" : "s"} (${money(selectedTotal)})`
                            : hasConfirmed
                              ? "Quick-book 1 more seat"
                              : `Join queue · 1 seat (${money(trip.base_fare_paise)})`}
                    </button>
                  </>
                )}

                <p className="muted small">
                  <UsersIcon size={13} /> One active queue slot at a time. Strict arrival order via Load-Balancer
                  NTP.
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
      <LockIcon size={14} /> Confirmed tickets can be cancelled anytime before departure (up to 90% instant
      refund). Late captures after hold expiry are auto-refunded 100%.
    </p>
  );
}
