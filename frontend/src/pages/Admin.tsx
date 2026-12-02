import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { AlertIcon, ArrowRightIcon, BoltIcon, RefreshIcon, UsersIcon } from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { useAuth } from "../lib/auth";
import { useToast } from "../lib/toast";
import { dateOnly, money, timeOnly, tripLabel } from "../lib/format";
import type { PlatformMetrics, Trip, TripMetrics } from "../lib/types";

export function AdminPage() {
  const { user, ready, openAuth } = useAuth();
  const { push } = useToast();
  const [platform, setPlatform] = useState<PlatformMetrics | null>(null);
  const [live, setLive] = useState<{ open_sales: number; waiting: number; admitted: number } | null>(null);
  const [trips, setTrips] = useState<Trip[]>([]);
  const [tripMetrics, setTripMetrics] = useState<TripMetrics | null>(null);
  const [selectedTrip, setSelectedTrip] = useState<string | null>(null);
  const [demoCount, setDemoCount] = useState(200);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  const load = useCallback(async () => {
    try {
      const [metricsRes, tripsRes] = await Promise.all([api.adminMetrics(), api.listTrips({})]);
      setPlatform(metricsRes.metrics);
      setLive(metricsRes.live);
      setTrips(tripsRes.trips);
      setError("");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not load operations data.");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!ready || !user || user.role !== "admin") return;
    void load();
    const timer = window.setInterval(() => void load(), 10000);
    return () => window.clearInterval(timer);
  }, [ready, user, load]);

  const openSale = async (tripId: string) => {
    setBusy(tripId);
    try {
      await api.adminOpenSale(tripId);
      push("Sale opened. The admission controller is filling the payment queue.", "success");
      await load();
    } catch (err) {
      push(err instanceof ApiError ? err.message : "Could not open the sale.", "error");
    } finally {
      setBusy("");
    }
  };

  const simulate = async (tripId: string) => {
    setBusy(tripId);
    try {
      const res = await api.adminDemoFill(tripId, demoCount);
      push(`${res.joined} synthetic riders joined · ${res.admitted} admitted immediately.`, "success");
      await load();
      await showMetrics(tripId);
    } catch (err) {
      push(err instanceof ApiError ? err.message : "Could not add demo riders.", "error");
    } finally {
      setBusy("");
    }
  };

  const showMetrics = async (tripId: string) => {
    setSelectedTrip(tripId);
    try {
      const res = await api.adminTripMetrics(tripId);
      setTripMetrics(res.metrics);
    } catch (err) {
      push(err instanceof ApiError ? err.message : "Could not load trip metrics.", "error");
    }
  };

  if (ready && !user) {
    return (
      <div className="container page">
        <div className="empty-state">
          <h1>Operations console</h1>
          <p className="muted">Sign in with an admin account to open sales and watch live queues.</p>
          <button type="button" className="btn btn-primary" onClick={openAuth}>
            Sign in
          </button>
        </div>
      </div>
    );
  }

  if (ready && user && user.role !== "admin") {
    return (
      <div className="container page">
        <div className="empty-state">
          <AlertIcon size={30} />
          <h1>Admins only</h1>
          <p className="muted">
            This account does not have the admin role. The seeded ops account is{" "}
            <code>admin@payqueue.dev</code>.
          </p>
          <Link to="/trips" className="btn btn-primary">
            Back to booking
          </Link>
        </div>
      </div>
    );
  }

  const successRate =
    platform && platform.payment_success + platform.payment_failed > 0
      ? Math.round(
          (platform.payment_success / (platform.payment_success + platform.payment_failed)) * 100,
        )
      : 0;

  return (
    <div className="container page admin-page">
      <header className="page-head">
        <div>
          <span className="eyebrow">Live operations</span>
          <h1 className="page-title">Queue control room</h1>
          <p className="muted">Durable truth from PostgreSQL, live depths from Redis.</p>
        </div>
        <button type="button" className="btn btn-ghost" onClick={() => void load()}>
          <RefreshIcon size={16} /> Refresh
        </button>
      </header>

      {error ? <div className="form-error">{error}</div> : null}

      {loading || !platform ? (
        <div className="metric-grid">
          {Array.from({ length: 4 }).map((_, index) => (
            <div key={index} className="metric-card skeleton" />
          ))}
        </div>
      ) : (
        <>
          <div className="metric-grid">
            <div className="metric-card">
              <span className="eyebrow">Revenue</span>
              <strong>{money(platform.revenue_paise)}</strong>
              <span className="muted small">{platform.confirmed} confirmed bookings</span>
            </div>
            <div className="metric-card">
              <span className="eyebrow">Waiting now</span>
              <strong>{live?.waiting ?? 0}</strong>
              <span className="muted small">
                {live?.admitted ?? 0} checkouts live · {live?.open_sales ?? 0} open sales
              </span>
            </div>
            <div className="metric-card">
              <span className="eyebrow">Payment success</span>
              <strong>{successRate}%</strong>
              <span className="muted small">
                {platform.payment_success} captured · {platform.payment_failed} failed
              </span>
            </div>
            <div className="metric-card">
              <span className="eyebrow">Needs attention</span>
              <strong>{platform.pending_refunds}</strong>
              <span className="muted small">
                pending refunds · {platform.outbox_backlog} outbox events queued
              </span>
            </div>
          </div>

          <section className="admin-section">
            <div className="section-head compact">
              <div>
                <h2>Sales</h2>
                <p className="muted small">Open a scheduled sale, then fill the queue to see promotion.</p>
              </div>
              <label className="inline-field">
                Demo riders
                <input
                  type="number"
                  min={1}
                  max={500}
                  value={demoCount}
                  onChange={(event) => setDemoCount(Number(event.target.value) || 1)}
                />
              </label>
            </div>

            <div className="table-wrap card">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>Departure</th>
                    <th>Route</th>
                    <th>Status</th>
                    <th>Seats</th>
                    <th>Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {trips.map((trip) => (
                    <tr key={trip.id} className={selectedTrip === trip.id ? "is-selected" : ""}>
                      <td>
                        <strong>{timeOnly(trip.departure_at)}</strong>
                        <span className="muted small block">{dateOnly(trip.departure_at)}</span>
                      </td>
                      <td>
                        <strong>
                          {trip.origin_city} <ArrowRightIcon size={13} /> {trip.destination_city}
                        </strong>
                        <span className="muted small block">
                          {trip.operator_name} · {trip.bus_name}
                        </span>
                      </td>
                      <td>
                        <span
                          className={`badge ${
                            trip.status === "OPEN"
                              ? "badge-success"
                              : trip.status === "SCHEDULED"
                                ? "badge-info"
                                : "badge-neutral"
                          }`}
                        >
                          {tripLabel(trip.status)}
                        </span>
                      </td>
                      <td>
                        <span className="mono small">
                          {trip.sold_seats} sold / {trip.held_seats} held / {trip.available_seats} free
                        </span>
                      </td>
                      <td>
                        <div className="row-actions">
                          {trip.status === "SCHEDULED" ? (
                            <button
                              type="button"
                              className="btn btn-primary btn-xs"
                              disabled={busy === trip.id}
                              onClick={() => void openSale(trip.id)}
                            >
                              <BoltIcon size={14} /> Open sale
                            </button>
                          ) : null}
                          <button
                            type="button"
                            className="btn btn-ghost btn-xs"
                            disabled={busy === trip.id || trip.status === "COMPLETE"}
                            onClick={() => void simulate(trip.id)}
                          >
                            <UsersIcon size={14} /> +{demoCount} riders
                          </button>
                          <button
                            type="button"
                            className="btn btn-ghost btn-xs"
                            onClick={() => void showMetrics(trip.id)}
                          >
                            Metrics
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>

          {tripMetrics ? (
            <section className="admin-section card trip-metrics">
              <div className="section-head compact">
                <div>
                  <h2>Trip metrics</h2>
                  <p className="muted small mono">{tripMetrics.trip_id}</p>
                </div>
                <button type="button" className="link-btn" onClick={() => setTripMetrics(null)}>
                  Close
                </button>
              </div>
              <div className="metric-grid inner">
                <div className="metric-card flat">
                  <span className="eyebrow">Sell-through</span>
                  <strong>
                    {tripMetrics.total_seats > 0
                      ? Math.round((tripMetrics.sold_seats / tripMetrics.total_seats) * 100)
                      : 0}
                    %
                  </strong>
                  <span className="muted small">
                    {tripMetrics.sold_seats}/{tripMetrics.total_seats} sold
                  </span>
                </div>
                <div className="metric-card flat">
                  <span className="eyebrow">Waiting / admitted</span>
                  <strong>
                    {tripMetrics.waiting} / {tripMetrics.admitted}
                  </strong>
                  <span className="muted small">{tripMetrics.promotions} promotions so far</span>
                </div>
                <div className="metric-card flat">
                  <span className="eyebrow">Outcomes</span>
                  <strong>
                    {tripMetrics.confirmed_bookings} paid
                  </strong>
                  <span className="muted small">
                    {tripMetrics.failed_bookings} failed · {tripMetrics.expired_bookings} expired
                  </span>
                </div>
                <div className="metric-card flat">
                  <span className="eyebrow">Payment</span>
                  <strong>{money(tripMetrics.revenue_paise)}</strong>
                  <span className="muted small">
                    {tripMetrics.payment_success}/{tripMetrics.payment_attempts} attempts succeeded · avg hold{" "}
                    {Math.round(tripMetrics.avg_hold_seconds)}s
                  </span>
                </div>
              </div>
            </section>
          ) : null}
        </>
      )}
    </div>
  );
}
