import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError } from "../lib/api";
import { clock, remainingSeconds } from "../lib/format";
import type { BookingState, CheckoutSession } from "../lib/types";
import { AlertIcon, LockIcon, RefreshIcon, XIcon } from "./Icons";

interface Props {
  bookingId: string;
  idempotencyKey: string;
  holdExpiresAt?: string | null;
  onClose: () => void;
  onSettled: (state: BookingState) => void;
}

type RazorpayResponse = {
  razorpay_order_id: string;
  razorpay_payment_id: string;
  razorpay_signature: string;
};

declare global {
  interface Window {
    Razorpay?: new (options: Record<string, unknown>) => { open: () => void };
  }
}

let razorpayLoader: Promise<void> | null = null;

function loadRazorpayScript(): Promise<void> {
  if (window.Razorpay) return Promise.resolve();
  if (razorpayLoader) return razorpayLoader;
  razorpayLoader = new Promise<void>((resolve, reject) => {
    const script = document.createElement("script");
    script.src = "https://checkout.razorpay.com/v1/checkout.js";
    script.async = true;
    script.onload = () => resolve();
    script.onerror = () => {
      razorpayLoader = null;
      reject(new Error("Razorpay Checkout could not be loaded."));
    };
    document.body.appendChild(script);
  });
  return razorpayLoader;
}

function errorMessage(err: unknown): string {
  if (err instanceof ApiError) return err.message;
  if (err instanceof Error) return err.message;
  return "The payment could not be started.";
}

export function CheckoutModal({ bookingId, idempotencyKey, holdExpiresAt, onClose, onSettled }: Props) {
  const [session, setSession] = useState<CheckoutSession | null>(null);
  const [error, setError] = useState("");
  const [starting, setStarting] = useState(true);
  const [remaining, setRemaining] = useState(() => remainingSeconds(holdExpiresAt));
  const settled = useRef(false);

  const settle = useCallback(
    (state: BookingState) => {
      if (settled.current) return;
      settled.current = true;
      onSettled(state);
    },
    [onSettled],
  );

  const start = useCallback(async () => {
    setStarting(true);
    setError("");
    try {
      const next = await api.pay(bookingId, idempotencyKey);
      setSession(next);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setStarting(false);
    }
  }, [bookingId, idempotencyKey]);

  useEffect(() => {
    void start();
  }, [start]);

  useEffect(() => {
    const timer = window.setInterval(() => setRemaining(remainingSeconds(holdExpiresAt)), 1000);
    return () => window.clearInterval(timer);
  }, [holdExpiresAt]);

  // Poll the booking: the webhook is authoritative and may land before or after the
  // browser callback. Polling converges the modal either way.
  useEffect(() => {
    let cancelled = false;
    const isHosted = session?.checkout.type === "hosted";
    const check = async () => {
      try {
        const view = await api.getBooking(bookingId);
        if (cancelled) return;
        const state = view.booking.state;
        if (state === "CONFIRMED") settle("CONFIRMED");
        else if (state === "FAILED" || state === "SOLD_OUT" || state === "CANCELLED") {
          settle(state);
        } else if (state === "EXPIRED") {
          // Keep the hosted sandbox frame open until either a late-capture refund is
          // recorded or the user dismisses it, so the expired warning and late-capture
          // simulation both work cleanly.
          if (!isHosted || view.refund) {
            settle("EXPIRED");
          }
        }
      } catch {
        /* transient; try again on the next tick */
      }
    };
    void check();
    const timer = window.setInterval(() => void check(), 2500);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [bookingId, session?.checkout.type, settle]);

  const openRazorpay = useCallback(async () => {
    const checkout = session?.checkout;
    if (!checkout || checkout.type !== "razorpay") return;
    try {
      await loadRazorpayScript();
    } catch (err) {
      setError(errorMessage(err));
      return;
    }
    const RazorpayCtor = window.Razorpay;
    if (!RazorpayCtor) {
      setError("Razorpay Checkout is unavailable in this browser.");
      return;
    }
    const rzp = new RazorpayCtor({
      key: checkout.key_id,
      order_id: checkout.order_id,
      amount: checkout.amount_paise,
      currency: checkout.currency,
      name: checkout.name,
      description: checkout.description,
      prefill: checkout.prefill,
      notes: checkout.notes,
      theme: { color: checkout.theme_color ?? "#0f766e" },
      handler: (response: RazorpayResponse) => {
        void api
          .verifyPayment(bookingId, response)
          .then(() => settle("CONFIRMED"))
          .catch((err: unknown) => setError(errorMessage(err)));
      },
      modal: {
        ondismiss: () => {
          /* keep the modal open; the booking stays pending until hold expiry */
        },
      },
    });
    rzp.open();
  }, [session, bookingId, settle]);

  useEffect(() => {
    if (session?.checkout.type === "razorpay") void openRazorpay();
  }, [session, openRazorpay]);

  useEffect(() => {
    const url = session?.checkout.checkout_url;
    if (!url) return;
    let origin = "";
    try {
      origin = new URL(url).origin;
    } catch {
      return;
    }
    const onMessage = (event: MessageEvent) => {
      if (event.origin !== origin) return;
      const data = event.data as { source?: string; type?: string; status?: string } | null;
      if (!data || data.source !== "payqueue-gateway" || data.type !== "payment.result") return;
      if (data.status === "captured" || data.status === "failed") {
        void api
          .getBooking(bookingId)
          .then((view) => {
            const state = view.booking.state;
            if (state === "CONFIRMED" || state === "FAILED" || state === "EXPIRED") settle(state);
          })
          .catch(() => {
            /* fall back to polling */
          });
      } else if (data.status === "done" || data.status === "dismissed") {
        void api
          .getBooking(bookingId)
          .then((view) => {
            const state = view.booking.state;
            if (
              state === "CONFIRMED" ||
              state === "FAILED" ||
              state === "EXPIRED" ||
              state === "SOLD_OUT" ||
              state === "CANCELLED"
            ) {
              settle(state);
            } else {
              onClose();
            }
          })
          .catch(() => onClose());
      }
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [session, bookingId, settle, onClose]);

  const hosted = session?.checkout.type === "hosted";
  const isStripe = session?.checkout.type === "stripe";
  const expired = remaining <= 0;

  return (
    <div className="modal-backdrop checkout-backdrop" role="presentation" onMouseDown={onClose}>
      <div
        className="checkout-modal"
        role="dialog"
        aria-modal="true"
        aria-label="Secure payment"
        onMouseDown={(event) => event.stopPropagation()}
      >
        <div className="checkout-head">
          <div className="checkout-title">
            <span className="secure-mark">
              <LockIcon size={16} />
            </span>
            <div>
              <strong>Secure payment</strong>
              <p className="muted small">
                {session ? `${session.payment.gateway} · order ${session.checkout.order_id.slice(0, 18)}` : "Opening the gateway…"}
              </p>
            </div>
          </div>
          <div className="checkout-head-right">
            <span className={`hold-pill ${expired ? "is-expired" : ""}`}>
              {expired ? "Hold expired" : `Seats held · ${clock(remaining)}`}
            </span>
            <button type="button" className="modal-close inline" aria-label="Close" onClick={onClose}>
              <XIcon size={18} />
            </button>
          </div>
        </div>

        <div className="checkout-body">
          {starting ? (
            <div className="checkout-loading">
              <span className="spinner large" />
              <p>Creating a payment order and locking your seats…</p>
            </div>
          ) : error ? (
            <div className="checkout-error">
              <span className="error-icon">
                <AlertIcon size={22} />
              </span>
              <h3>Payment could not start</h3>
              <p>{error}</p>
              <div className="checkout-error-actions">
                <button type="button" className="btn btn-primary" onClick={() => void start()}>
                  <RefreshIcon size={16} /> Try again
                </button>
                <button type="button" className="btn btn-ghost" onClick={onClose}>
                  Close
                </button>
              </div>
            </div>
          ) : session && hosted ? (
            <iframe
              className="gateway-frame"
              title="PayQueue sandbox checkout"
              src={session.checkout.checkout_url}
              allow="payment"
            />
          ) : session && isStripe ? (
            <div className="checkout-provider">
              <span className="spinner large" />
              <h3>Continue on Stripe Checkout</h3>
              <p>
                Complete payment securely on Stripe. Your booking confirms automatically via signed webhook or
                on return.
              </p>
              <a
                href={session.checkout.checkout_url ?? "#"}
                className="btn btn-primary"
                rel="noopener noreferrer"
              >
                Pay with Stripe
              </a>
            </div>
          ) : session ? (
            <div className="checkout-provider">
              <span className="spinner large" />
              <h3>Razorpay Checkout is open</h3>
              <p>
                Complete the payment in the Razorpay window. This page will confirm automatically when the
                signed webhook arrives.
              </p>
              <button type="button" className="btn btn-primary" onClick={() => void openRazorpay()}>
                Reopen Razorpay Checkout
              </button>
            </div>
          ) : null}
        </div>

        <div className="checkout-foot">
          <span className={`status-dot ${expired ? "warn" : ""}`} />
          <p>
            {expired
              ? "This hold has expired. If the bank captures the payment late, PayQueue refunds it automatically."
              : "Confirmation comes from a signed gateway webhook — closing this tab after paying is safe."}
          </p>
        </div>
      </div>
    </div>
  );
}
