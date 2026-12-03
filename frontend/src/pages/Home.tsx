import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Countdown } from "../components/Countdown";
import {
  ArrowRightIcon,
  BoltIcon,
  ClockIcon,
  SearchIcon,
  SeatIcon,
  ShieldIcon,
  SwapIcon,
  UsersIcon,
} from "../components/Icons";
import { api } from "../lib/api";
import { duration, isoDate, money, timeOnly, tripLabel } from "../lib/format";
import type { Trip } from "../lib/types";

const FALLBACK_CITIES = ["Bengaluru", "Chennai", "Mumbai", "Pune", "Hyderabad", "Delhi", "Jaipur"];

export function HomePage() {
  const navigate = useNavigate();
  const [trips, setTrips] = useState<Trip[]>([]);
  const [from, setFrom] = useState("Bengaluru");
  const [to, setTo] = useState("Chennai");
  const [date, setDate] = useState(isoDate(1));

  const refreshTrips = () => {
    api
      .listTrips({})
      .then((res) => setTrips(res.trips))
      .catch(() => {
        /* the search form still works with the fallback city list */
      });
  };

  useEffect(() => {
    let alive = true;
    api
      .listTrips({})
      .then((res) => {
        if (alive) setTrips(res.trips);
      })
      .catch(() => {
        /* the search form still works with the fallback city list */
      });
    return () => {
      alive = false;
    };
  }, []);

  const cities = useMemo(() => {
    const set = new Set<string>();
    trips.forEach((trip) => {
      set.add(trip.origin_city);
      set.add(trip.destination_city);
    });
    return set.size > 0 ? Array.from(set).sort() : FALLBACK_CITIES;
  }, [trips]);

  const featured = useMemo(() => trips.filter((trip) => trip.status === "OPEN").slice(0, 3), [trips]);
  const flash = useMemo(
    () =>
      trips.find(
        (trip) => trip.status === "SCHEDULED" && new Date(trip.sale_open_at).getTime() > Date.now(),
      ),
    [trips],
  );

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const params = new URLSearchParams({ from, to, date });
    navigate(`/trips?${params.toString()}`);
  };

  const swap = () => {
    setFrom(to);
    setTo(from);
  };

  return (
    <>
      <section className="hero">
        <div className="container hero-grid">
          <div className="hero-copy">
            <span className="eyebrow">
              <span className="pulse-dot" /> Dual-queue booking
            </span>
            <h1>
              Every seat has <em>one</em> owner.
              <br />
              Every rider gets a fair turn.
            </h1>
            <p className="lede">
              PayQueue admits only as many checkouts as there are unsold seats. Everyone else waits in a
              strict FIFO room — and moves up the instant a payment fails or a hold expires.
            </p>
            <div className="hero-points">
              <span>
                <ShieldIcon size={16} /> No double allocation
              </span>
              <span>
                <UsersIcon size={16} /> Strict FIFO, no priority lanes
              </span>
              <span>
                <ClockIcon size={16} /> Holds expire automatically
              </span>
            </div>
          </div>

          <div className="hero-visual" aria-hidden="true">
            <div className="queue-demo">
              <div className="queue-demo-head">
                <span className="live-dot" />
                <strong>Payment queue</strong>
                <span className="queue-capacity">30 / 30 slots</span>
              </div>
              <ul className="queue-slots">
                <li>
                  <span className="slot-user">u1</span>
                  <span className="slot-seat">L01</span>
                  <span className="slot-timer">4:12</span>
                </li>
                <li>
                  <span className="slot-user">u2</span>
                  <span className="slot-seat">L02</span>
                  <span className="slot-timer">3:48</span>
                </li>
                <li className="slot-failing">
                  <span className="slot-user">u3</span>
                  <span className="slot-seat">L03</span>
                  <span className="slot-timer">declined</span>
                </li>
              </ul>
              <div className="queue-demo-divider">
                <span>Waiting room · 312 riders</span>
                <span className="promote-tag">promote → L03</span>
              </div>
              <div className="queue-waiters">
                {Array.from({ length: 8 }).map((_, index) => (
                  <span key={index} className={index === 0 ? "waiter-next" : undefined} />
                ))}
              </div>
              <p className="queue-demo-note">Payment queue capacity = unsold seats, always.</p>
            </div>
          </div>
        </div>
      </section>

      <section className="container search-section">
        <form className="search-card" onSubmit={submit}>
          <div className="search-fields">
            <label className="search-field">
              <span>From</span>
              <select value={from} onChange={(event) => setFrom(event.target.value)}>
                {cities.map((city) => (
                  <option key={city} value={city}>
                    {city}
                  </option>
                ))}
              </select>
            </label>
            <button type="button" className="swap-btn" onClick={swap} aria-label="Swap cities">
              <SwapIcon size={16} />
            </button>
            <label className="search-field">
              <span>To</span>
              <select value={to} onChange={(event) => setTo(event.target.value)}>
                {cities.map((city) => (
                  <option key={city} value={city}>
                    {city}
                  </option>
                ))}
              </select>
            </label>
            <label className="search-field">
              <span>Travel date</span>
              <input
                type="date"
                value={date}
                min={isoDate(0)}
                onChange={(event) => setDate(event.target.value)}
              />
            </label>
            <button type="submit" className="btn btn-primary search-submit">
              <SearchIcon size={18} /> Search seats
            </button>
          </div>
        </form>
      </section>

      {flash ? (
        <section className="container">
          <Link to={`/trips/${flash.id}`} className="flash-banner">
            <span className="flash-bolt">
              <BoltIcon size={18} />
            </span>
            <div className="flash-copy">
              <strong>Flash sale · {flash.origin_city} → {flash.destination_city}</strong>
              <span className="small">
                {flash.total_seats} seats · {flash.max_seats_per_user} per rider · opens{" "}
                {timeOnly(flash.sale_open_at)}
              </span>
            </div>
            <span className="flash-countdown">
              <Countdown to={flash.sale_open_at} format="long" onExpire={refreshTrips} />
            </span>
            <span className="flash-cta">
              Join waiting room <ArrowRightIcon size={16} />
            </span>
          </Link>
        </section>
      ) : null}

      <section className="container section">
        <div className="section-head">
          <div>
            <span className="eyebrow">On sale now</span>
            <h2>Seats you can actually get</h2>
          </div>
          <Link to={`/trips?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}&date=${date}`} className="text-link">
            See all departures <ArrowRightIcon size={15} />
          </Link>
        </div>

        <div className="trip-grid">
          {featured.length === 0
            ? Array.from({ length: 3 }).map((_, index) => <div key={index} className="trip-card skeleton" />)
            : featured.map((trip) => (
                <Link key={trip.id} to={`/trips/${trip.id}`} className="trip-card">
                  <div className="trip-card-top">
                    <div>
                      <strong className="operator">{trip.operator_name}</strong>
                      <span className="muted small">
                        {trip.bus_name} · {trip.bus_type.replaceAll("_", " ").toLowerCase()}
                      </span>
                    </div>
                    <span className="badge badge-success">{tripLabel(trip.status)}</span>
                  </div>
                  <div className="trip-times">
                    <div>
                      <strong>{timeOnly(trip.departure_at)}</strong>
                      <span>{trip.origin_city}</span>
                    </div>
                    <div className="trip-line">
                      <span>{duration(trip.duration_minutes)}</span>
                      <i />
                    </div>
                    <div className="align-right">
                      <strong>{timeOnly(trip.arrival_at)}</strong>
                      <span>{trip.destination_city}</span>
                    </div>
                  </div>
                  <div className="trip-card-foot">
                    <span className="muted small">{trip.available_seats} seats left</span>
                    <span className="price-sm">
                      {money(trip.base_fare_paise)} <em>onwards</em>
                    </span>
                  </div>
                </Link>
              ))}
        </div>
      </section>

      <section className="container section">
        <div className="section-head">
          <div>
            <span className="eyebrow">How the queue works</span>
            <h2>Fairness, not luck</h2>
          </div>
        </div>
        <div className="how-grid">
          <article className="how-card">
            <span className="how-num">01</span>
            <SeatIcon size={22} />
            <h3>Pick up to 6 seats</h3>
            <p>
              Choose up to 6 seats per booking with boarding stops &amp; passenger details — plus book again
              anytime for larger groups.
            </p>
          </article>
          <article className="how-card">
            <span className="how-num">02</span>
            <UsersIcon size={22} />
            <h3>Join a single line</h3>
            <p>
              One valid token per rider, ordered by arrival. The first riders whose seats can be held move
              to checkout immediately.
            </p>
          </article>
          <article className="how-card">
            <span className="how-num">03</span>
            <ClockIcon size={22} />
            <h3>Pay inside the hold</h3>
            <p>
              Your seats are locked while you pay. If the payment fails or time runs out, the next rider in
              line takes the seat.
            </p>
          </article>
        </div>
      </section>

      <section className="container section">
        <div className="trust-strip">
          <div>
            <strong>PostgreSQL</strong>
            <span>seat state, bookings, payment ledger</span>
          </div>
          <div>
            <strong>Redis</strong>
            <span>FIFO waiting room, atomic promotion</span>
          </div>
          <div>
            <strong>Signed webhooks</strong>
            <span>idempotent payment convergence</span>
          </div>
          <div>
            <strong>Easy cancellation</strong>
            <span>up to 90% instant refund</span>
          </div>
        </div>
      </section>
    </>
  );
}
