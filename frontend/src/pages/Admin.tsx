import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import {
  AlertIcon,
  ArrowRightIcon,
  BoltIcon,
  CheckIcon,
  LockIcon,
  RefreshIcon,
  ShieldIcon,
  UsersIcon,
} from "../components/Icons";
import { api, ApiError } from "../lib/api";
import { useAuth } from "../lib/auth";
import { useToast } from "../lib/toast";
import { dateOnly, money, timeOnly, tripLabel } from "../lib/format";
import type { PaymentSettingsView, PlatformMetrics, Trip, TripMetrics } from "../lib/types";

type GatewayChoice = "mock" | "razorpay" | "stripe";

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

  // Payment Mode & Bank Settlement state
  const [paySettings, setPaySettings] = useState<PaymentSettingsView | null>(null);
  const [selectedGw, setSelectedGw] = useState<GatewayChoice>("mock");
  const [bankHolder, setBankHolder] = useState("");
  const [bankName, setBankName] = useState("");
  const [bankAcct, setBankAcct] = useState("");
  const [bankIfsc, setBankIfsc] = useState("");
  const [settlementUpi, setSettlementUpi] = useState("");
  const [rzpKeyId, setRzpKeyId] = useState("");
  const [rzpKeySecret, setRzpKeySecret] = useState("");
  const [rzpWebhookSecret, setRzpWebhookSecret] = useState("");
  const [stripePubKey, setStripePubKey] = useState("");
  const [stripeSecKey, setStripeSecKey] = useState("");
  const [stripeWhSecret, setStripeWhSecret] = useState("");
  const [savingSettings, setSavingSettings] = useState(false);
  const [testingGw, setTestingGw] = useState(false);
  const [testBanner, setTestBanner] = useState<{ ok: boolean; text: string } | null>(null);

  const hydratePaymentForm = useCallback((s: PaymentSettingsView) => {
    setPaySettings(s);
    setSelectedGw(s.active_gateway);
    setBankHolder(s.bank_account_holder);
    setBankName(s.bank_name);
    setBankAcct(s.bank_account_masked);
    setBankIfsc(s.bank_ifsc);
    setSettlementUpi(s.settlement_upi_id);
    setRzpKeyId(s.razorpay_key_id);
    setRzpKeySecret("");
    setRzpWebhookSecret("");
    setStripePubKey(s.stripe_publishable_key);
    setStripeSecKey("");
    setStripeWhSecret("");
  }, []);

  const load = useCallback(
    async (refreshForm = false) => {
      try {
        const [metricsRes, tripsRes, settingsRes] = await Promise.all([
          api.adminMetrics(),
          api.listTrips({}),
          api.adminGetPaymentSettings(),
        ]);
        setPlatform(metricsRes.metrics);
        setLive(metricsRes.live);
        setTrips(tripsRes.trips);
        if (refreshForm || !paySettings) {
          hydratePaymentForm(settingsRes.settings);
        } else {
          setPaySettings(settingsRes.settings);
        }
        setError("");
      } catch (err) {
        setError(err instanceof ApiError ? err.message : "Could not load operations data.");
      } finally {
        setLoading(false);
      }
    },
    [hydratePaymentForm, paySettings],
  );

  useEffect(() => {
    if (!ready || !user || user.role !== "admin") return;
    void load(true);
    const timer = window.setInterval(() => void load(false), 10000);
    return () => window.clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready, user]);

  const savePaymentMode = async (overrideGateway?: GatewayChoice) => {
    const targetGateway = overrideGateway ?? selectedGw;
    setSavingSettings(true);
    setTestBanner(null);
    try {
      const res = await api.adminSavePaymentSettings({
        active_gateway: targetGateway,
        bank_account_holder: bankHolder,
        bank_name: bankName,
        bank_account_masked: bankAcct,
        bank_ifsc: bankIfsc,
        settlement_upi_id: settlementUpi,
        razorpay_key_id: rzpKeyId,
        razorpay_key_secret: rzpKeySecret || undefined,
        razorpay_webhook_secret: rzpWebhookSecret || undefined,
        stripe_publishable_key: stripePubKey,
        stripe_secret_key: stripeSecKey || undefined,
        stripe_webhook_secret: stripeWhSecret || undefined,
      });
      hydratePaymentForm(res.settings);
      push(
        res.settings.active_gateway === "mock"
          ? "Simulation Mode is ACTIVE across all servers."
          : `${res.settings.active_gateway.toUpperCase()} gateway is now ACTIVE across all servers!`,
        "success",
      );
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : "Could not save payment settings.";
      setTestBanner({ ok: false, text: msg });
      push(msg, "error");
    } finally {
      setSavingSettings(false);
    }
  };

  const testGateway = async (provider?: GatewayChoice) => {
    const target = provider ?? selectedGw;
    setTestingGw(true);
    setTestBanner(null);
    try {
      const res = await api.adminTestPaymentSettings({
        provider: target,
        active_gateway: target,
        razorpay_key_id: rzpKeyId,
        razorpay_key_secret: rzpKeySecret || undefined,
        stripe_secret_key: stripeSecKey || undefined,
      });
      setTestBanner({ ok: true, text: res.message });
      push(res.message, "success");
    } catch (err) {
      const msg = err instanceof ApiError ? err.message : "Connection test failed.";
      setTestBanner({ ok: false, text: msg });
      push(msg, "error");
    } finally {
      setTestingGw(false);
    }
  };

  const copyWebhook = (url: string) => {
    void navigator.clipboard?.writeText(url);
    push("Webhook URL copied to clipboard.", "info");
  };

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

  const resetTripDemo = async (tripId: string, fullReset = false) => {
    if (
      fullReset &&
      !window.confirm("Reset this entire bus back to 100% available seats (clears all holds, queue, and sold seats)?")
    ) {
      return;
    }
    setBusy(tripId);
    try {
      const res = await api.adminResetTripDemo(tripId, fullReset);
      push(
        fullReset
          ? `Bus reset complete (${res.reset_sold_seats} seats restored to AVAILABLE).`
          : `Cleared ${res.released_holds} demo holds and ${res.cleared_waiting} waiting bots.`,
        "success",
      );
      await load();
      if (selectedTrip === tripId) await showMetrics(tripId);
    } catch (err) {
      push(err instanceof ApiError ? err.message : "Could not reset demo riders.", "error");
    } finally {
      setBusy("");
    }
  };

  const resetAllDemo = async () => {
    if (!window.confirm("Clear all synthetic demo.* holds and waiting bots across every departure?")) return;
    setBusy("all-demo");
    try {
      const res = await api.adminResetAllDemo();
      push(
        `Cleared ${res.released_holds} demo holds and ${res.cleared_waiting} waiting bots across ${res.affected_trips.length} trip(s).`,
        "success",
      );
      await load();
    } catch (err) {
      push(err instanceof ApiError ? err.message : "Could not clear demo bots.", "error");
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
          <p className="muted">Sign in with an admin account to open sales and manage payment gateways.</p>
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

  const liveActiveGw = paySettings?.active_gateway ?? "mock";

  return (
    <div className="container page admin-page">
      <header className="page-head">
        <div>
          <span className="eyebrow">Live operations</span>
          <h1 className="page-title">Queue &amp; payment control room</h1>
          <p className="muted">Durable truth from PostgreSQL, live depths from Redis, hot-swappable payment gateways.</p>
        </div>
        <button type="button" className="btn btn-ghost" onClick={() => void load(true)}>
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
              <span className="eyebrow">Active checkout mode</span>
              <strong>{liveActiveGw === "mock" ? "Simulation" : liveActiveGw.toUpperCase()}</strong>
              <span className="muted small">
                {platform.pending_refunds} pending refunds · {platform.outbox_backlog} outbox queued
              </span>
            </div>
          </div>

          <section className="admin-section card gateway-panel">
            <div className="section-head compact">
              <div>
                <span className="eyebrow">Payment routing &amp; bank payout</span>
                <h2>Simulation Mode vs. Real Bank Settlement</h2>
                <p className="muted small">
                  Keep <strong>Simulation Mode</strong> ON for free demos &amp; load tests, or switch to{" "}
                  <strong>Razorpay / Stripe</strong> anytime to receive real UPI &amp; Card payouts in your bank
                  account — zero server restarts required.
                </p>
              </div>
              {liveActiveGw !== "mock" ? (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  disabled={savingSettings}
                  onClick={() => void savePaymentMode("mock")}
                >
                  Switch back to Simulation
                </button>
              ) : (
                <span className="badge badge-success">
                  <CheckIcon size={13} /> Simulation active
                </span>
              )}
            </div>

            <div className="gw-mode-grid">
              <button
                type="button"
                className={`gw-mode-card ${selectedGw === "mock" ? "is-selected" : ""}`}
                onClick={() => {
                  setSelectedGw("mock");
                  setTestBanner(null);
                }}
              >
                <div className="gw-mode-top">
                  <strong>1. Simulation (Sandbox PSP)</strong>
                  <span className={`badge ${liveActiveGw === "mock" ? "badge-success" : "badge-neutral"}`}>
                    {liveActiveGw === "mock" ? "LIVE ACTIVE" : "READY"}
                  </span>
                </div>
                <p className="muted small">
                  Interactive UPI, Card, Decline (<code>fail@okhdfc</code>), Timeout &amp; Late-Capture simulator on{" "}
                  <code>:4292</code>. Charges ₹0 real money.
                </p>
              </button>

              <button
                type="button"
                className={`gw-mode-card ${selectedGw === "razorpay" ? "is-selected" : ""}`}
                onClick={() => {
                  setSelectedGw("razorpay");
                  setTestBanner(null);
                }}
              >
                <div className="gw-mode-top">
                  <strong>2. Razorpay (UPI / Cards → Bank)</strong>
                  <span
                    className={`badge ${
                      liveActiveGw === "razorpay"
                        ? "badge-success"
                        : paySettings?.razorpay_configured
                          ? "badge-info"
                          : "badge-neutral"
                    }`}
                  >
                    {liveActiveGw === "razorpay"
                      ? `ACTIVE (${paySettings?.razorpay_mode.toUpperCase()})`
                      : paySettings?.razorpay_configured
                        ? `${paySettings.razorpay_mode.toUpperCase()} SAVED`
                        : "ADD KEYS"}
                  </span>
                </div>
                <p className="muted small">
                  Accept real GPay, PhonePe, Paytm UPI, Cards &amp; NetBanking; Razorpay settles funds directly to
                  your linked Indian bank account / IFSC.
                </p>
              </button>

              <button
                type="button"
                className={`gw-mode-card ${selectedGw === "stripe" ? "is-selected" : ""}`}
                onClick={() => {
                  setSelectedGw("stripe");
                  setTestBanner(null);
                }}
              >
                <div className="gw-mode-top">
                  <strong>3. Stripe (Global Cards → Bank)</strong>
                  <span
                    className={`badge ${
                      liveActiveGw === "stripe"
                        ? "badge-success"
                        : paySettings?.stripe_configured
                          ? "badge-info"
                          : "badge-neutral"
                    }`}
                  >
                    {liveActiveGw === "stripe"
                      ? `ACTIVE (${paySettings?.stripe_mode.toUpperCase()})`
                      : paySettings?.stripe_configured
                        ? `${paySettings.stripe_mode.toUpperCase()} SAVED`
                        : "ADD KEYS"}
                  </span>
                </div>
                <p className="muted small">
                  Hosted Stripe Checkout for domestic &amp; international cards; payouts settle directly to your
                  Stripe-connected bank account.
                </p>
              </button>
            </div>

            {selectedGw === "mock" ? (
              <div className="gw-config-box">
                <div className="sim-info-row">
                  <div>
                    <strong>Simulation Mode is selected</strong>
                    <p className="muted small">
                      All new checkouts open the hosted PayQueue Sandbox PSP. Existing Razorpay/Stripe keys &amp;
                      bank details stay encrypted in PostgreSQL so you can switch modes in one click.
                    </p>
                  </div>
                  <div className="row-actions">
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={testingGw}
                      onClick={() => void testGateway("mock")}
                    >
                      {testingGw ? "Testing…" : "Test Sandbox PSP"}
                    </button>
                    {liveActiveGw !== "mock" ? (
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={savingSettings}
                        onClick={() => void savePaymentMode("mock")}
                      >
                        {savingSettings ? "Switching…" : "Activate Simulation Now"}
                      </button>
                    ) : null}
                  </div>
                </div>
              </div>
            ) : (
              <div className="gw-config-box">
                <div className="gw-two-col">
                  <div className="gw-col">
                    <h4>
                      <LockIcon size={15} />{" "}
                      {selectedGw === "razorpay" ? "Razorpay API Credentials" : "Stripe API Credentials"}
                    </h4>
                    <p className="muted small">
                      Secrets are encrypted at rest with AES-256-GCM in PostgreSQL. Leave secret fields blank to
                      keep previously saved secrets.
                    </p>

                    {selectedGw === "razorpay" ? (
                      <div className="gw-fields">
                        <label className="field compact-field">
                          <span>Razorpay Key ID (rzp_live_… for real bank payout, rzp_test_… for test)</span>
                          <input
                            type="text"
                            placeholder="rzp_live_xxxxxxxxxxxxxx"
                            value={rzpKeyId}
                            onChange={(e) => setRzpKeyId(e.target.value)}
                          />
                        </label>
                        <label className="field compact-field">
                          <span>
                            Razorpay Key Secret{" "}
                            {paySettings?.razorpay_key_secret_mask
                              ? `(saved: ${paySettings.razorpay_key_secret_mask})`
                              : ""}
                          </span>
                          <input
                            type="password"
                            placeholder={
                              paySettings?.razorpay_key_secret_mask
                                ? "Leave blank to keep saved secret"
                                : "Enter Key Secret from Razorpay Dashboard"
                            }
                            value={rzpKeySecret}
                            onChange={(e) => setRzpKeySecret(e.target.value)}
                          />
                        </label>
                        <label className="field compact-field">
                          <span>
                            Webhook Secret{" "}
                            {paySettings?.razorpay_webhook_secret_mask
                              ? `(saved: ${paySettings.razorpay_webhook_secret_mask})`
                              : ""}
                          </span>
                          <input
                            type="password"
                            placeholder={
                              paySettings?.razorpay_webhook_secret_mask
                                ? "Leave blank to keep saved webhook secret"
                                : "Min 8+ chars secret configured on Razorpay Webhook"
                            }
                            value={rzpWebhookSecret}
                            onChange={(e) => setRzpWebhookSecret(e.target.value)}
                          />
                        </label>
                        {paySettings?.webhook_url_razorpay ? (
                          <div className="webhook-copy-row">
                            <span className="mono small">{paySettings.webhook_url_razorpay}</span>
                            <button
                              type="button"
                              className="link-btn"
                              onClick={() => copyWebhook(paySettings.webhook_url_razorpay)}
                            >
                              Copy Webhook URL
                            </button>
                          </div>
                        ) : null}
                      </div>
                    ) : (
                      <div className="gw-fields">
                        <label className="field compact-field">
                          <span>Stripe Publishable Key (pk_live_… or pk_test_…)</span>
                          <input
                            type="text"
                            placeholder="pk_live_xxxxxxxxxxxxxx"
                            value={stripePubKey}
                            onChange={(e) => setStripePubKey(e.target.value)}
                          />
                        </label>
                        <label className="field compact-field">
                          <span>
                            Stripe Secret Key{" "}
                            {paySettings?.stripe_secret_key_mask
                              ? `(saved: ${paySettings.stripe_secret_key_mask})`
                              : ""}
                          </span>
                          <input
                            type="password"
                            placeholder={
                              paySettings?.stripe_secret_key_mask
                                ? "Leave blank to keep saved secret"
                                : "sk_live_… (real payout) or sk_test_…"
                            }
                            value={stripeSecKey}
                            onChange={(e) => setStripeSecKey(e.target.value)}
                          />
                        </label>
                        <label className="field compact-field">
                          <span>
                            Stripe Webhook Signing Secret{" "}
                            {paySettings?.stripe_webhook_secret_mask
                              ? `(saved: ${paySettings.stripe_webhook_secret_mask})`
                              : ""}
                          </span>
                          <input
                            type="password"
                            placeholder={
                              paySettings?.stripe_webhook_secret_mask
                                ? "Leave blank to keep saved whsec_"
                                : "whsec_xxxxxxxxxxxxxxxx"
                            }
                            value={stripeWhSecret}
                            onChange={(e) => setStripeWhSecret(e.target.value)}
                          />
                        </label>
                        {paySettings?.webhook_url_stripe ? (
                          <div className="webhook-copy-row">
                            <span className="mono small">{paySettings.webhook_url_stripe}</span>
                            <button
                              type="button"
                              className="link-btn"
                              onClick={() => copyWebhook(paySettings.webhook_url_stripe)}
                            >
                              Copy Webhook URL
                            </button>
                          </div>
                        ) : null}
                      </div>
                    )}
                  </div>

                  <div className="gw-col">
                    <h4>
                      <ShieldIcon size={15} /> Settlement Bank Account Reference
                    </h4>
                    <p className="muted small">
                      Link this bank account inside your {selectedGw === "razorpay" ? "Razorpay" : "Stripe"} KYC
                      dashboard; record your payout details here for operator settlement tracking.
                    </p>
                    <div className="gw-fields">
                      <label className="field compact-field">
                        <span>Beneficiary / Account Holder Name</span>
                        <input
                          type="text"
                          placeholder="e.g. Rahul Razz"
                          value={bankHolder}
                          onChange={(e) => setBankHolder(e.target.value)}
                        />
                      </label>
                      <div className="gw-inline-two">
                        <label className="field compact-field">
                          <span>Bank Name</span>
                          <input
                            type="text"
                            placeholder="e.g. State Bank of India"
                            value={bankName}
                            onChange={(e) => setBankName(e.target.value)}
                          />
                        </label>
                        <label className="field compact-field">
                          <span>IFSC Code</span>
                          <input
                            type="text"
                            placeholder="e.g. SBIN0018290"
                            value={bankIfsc}
                            onChange={(e) => setBankIfsc(e.target.value.toUpperCase())}
                          />
                        </label>
                      </div>
                      <div className="gw-inline-two">
                        <label className="field compact-field">
                          <span>Account Number (Masked / Last 4)</span>
                          <input
                            type="text"
                            placeholder="XXXX-XXXX-4821"
                            value={bankAcct}
                            onChange={(e) => setBankAcct(e.target.value)}
                          />
                        </label>
                        <label className="field compact-field">
                          <span>Merchant UPI ID (Optional)</span>
                          <input
                            type="text"
                            placeholder="merchant@okhdfcbank"
                            value={settlementUpi}
                            onChange={(e) => setSettlementUpi(e.target.value)}
                          />
                        </label>
                      </div>
                    </div>
                  </div>
                </div>

                <div className="gw-actions-bar">
                  <span className="muted small">
                    Switching modes syncs across <code>sys2</code>, <code>sys3</code>, and <code>sys4</code> via
                    PostgreSQL + Redis Pub/Sub.
                  </span>
                  <div className="row-actions">
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={testingGw || savingSettings}
                      onClick={() => void testGateway(selectedGw)}
                    >
                      {testingGw ? "Verifying API…" : `Test ${selectedGw === "razorpay" ? "Razorpay" : "Stripe"} Keys`}
                    </button>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={savingSettings}
                      onClick={() => void savePaymentMode(selectedGw)}
                    >
                      {savingSettings
                        ? "Saving…"
                        : `Save & Activate ${selectedGw === "razorpay" ? "Razorpay" : "Stripe"}`}
                    </button>
                  </div>
                </div>
              </div>
            )}

            {testBanner ? (
              <div className={`gw-test-banner ${testBanner.ok ? "is-ok" : "is-err"}`}>
                {testBanner.ok ? <CheckIcon size={15} /> : <AlertIcon size={15} />}
                <span>{testBanner.text}</span>
              </div>
            ) : null}
          </section>

          <section className="admin-section">
            <div className="section-head compact">
              <div>
                <h2>Sales</h2>
                <p className="muted small">
                  Open a scheduled sale, simulate a surge, or reset demo bots / bus inventory in one click.
                </p>
              </div>
              <div className="row-actions">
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
                <button
                  type="button"
                  className="btn btn-danger-outline btn-sm"
                  disabled={busy === "all-demo"}
                  onClick={() => void resetAllDemo()}
                >
                  {busy === "all-demo" ? "Clearing…" : "Clear all demo bots"}
                </button>
              </div>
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
                          {trip.held_seats > 0 ? (
                            <button
                              type="button"
                              className="btn btn-danger-outline btn-xs"
                              disabled={busy === trip.id}
                              onClick={() => void resetTripDemo(trip.id, false)}
                            >
                              Clear demo
                            </button>
                          ) : null}
                          {trip.held_seats > 0 || trip.sold_seats > 0 || trip.status === "COMPLETE" ? (
                            <button
                              type="button"
                              className="btn btn-ghost btn-xs"
                              disabled={busy === trip.id}
                              onClick={() => void resetTripDemo(trip.id, true)}
                            >
                              Reset bus
                            </button>
                          ) : null}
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
                  <strong>{tripMetrics.confirmed_bookings} paid</strong>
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
