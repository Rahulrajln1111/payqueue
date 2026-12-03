import { useEffect, useMemo, useState } from "react";
import { api, ApiError } from "../lib/api";
import { money } from "../lib/format";
import type { BookingView, CancellationPreview } from "../lib/types";
import { AlertIcon, CheckIcon, XIcon } from "./Icons";

interface Props {
  view: BookingView;
  onClose: () => void;
  onCancelled: (updated: BookingView) => void;
}

const REASONS = [
  "Change of travel plans",
  "Booked wrong date or seat",
  "Found an earlier departure",
  "Personal / medical reason",
];

export function CancelBookingModal({ view, onClose, onCancelled }: Props) {
  const liveSeats = view.seats ?? [];
  const [selectedSeats, setSelectedSeats] = useState<string[]>(() => liveSeats.map((s) => s.seat_id));
  const [reason, setReason] = useState(REASONS[0]);
  const [preview, setPreview] = useState<CancellationPreview | null>(view.cancellation_preview ?? null);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (selectedSeats.length === 0) return;
    let alive = true;
    const isAll = selectedSeats.length === liveSeats.length;
    api
      .cancelPreview(view.booking.id, isAll ? undefined : selectedSeats)
      .then((res) => {
        if (alive) setPreview(res.preview);
      })
      .catch(() => {
        /* fallback to client calculation */
      });
    return () => {
      alive = false;
    };
  }, [view.booking.id, selectedSeats, liveSeats.length]);

  const computedPreview = useMemo(() => {
    const selectedSet = new Set(selectedSeats);
    const baseFare = liveSeats
      .filter((s) => selectedSet.has(s.seat_id))
      .reduce((sum, s) => sum + s.fare_paise, 0);
    const pct = preview?.refund_percent ?? view.cancellation_preview?.refund_percent ?? 90;
    const refund = Math.floor((baseFare * pct) / 100);
    const fee = baseFare - refund;
    return {
      allowed: preview?.allowed ?? view.cancellation_preview?.allowed ?? true,
      disallowReason: preview?.reason ?? view.cancellation_preview?.reason ?? "",
      appliedTier: preview?.applied_tier ?? view.cancellation_preview?.applied_tier ?? "Standard policy",
      refundPercent: pct,
      baseAmountPaise: baseFare,
      refundAmountPaise: refund,
      feePaise: fee,
      tiers: preview?.tiers ?? view.cancellation_preview?.tiers ?? [],
    };
  }, [liveSeats, selectedSeats, preview, view.cancellation_preview]);

  const toggleSeat = (seatId: string) => {
    setError("");
    setSelectedSeats((prev) =>
      prev.includes(seatId) ? prev.filter((id) => id !== seatId) : [...prev, seatId],
    );
  };

  const confirmCancel = async () => {
    if (selectedSeats.length === 0) {
      setError("Select at least one seat to cancel.");
      return;
    }
    setSubmitting(true);
    setError("");
    try {
      const isAll = selectedSeats.length === liveSeats.length;
      const updated = await api.cancelBooking(view.booking.id, {
        seat_ids: isAll ? undefined : selectedSeats,
        reason,
      });
      onCancelled(updated);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not cancel the ticket.");
    } finally {
      setSubmitting(false);
    }
  };

  const isPartial = selectedSeats.length > 0 && selectedSeats.length < liveSeats.length;

  return (
    <div className="modal-backdrop" role="presentation" onMouseDown={onClose}>
      <div
        className="cancel-modal card"
        role="dialog"
        aria-modal="true"
        aria-label="Cancel ticket"
        onMouseDown={(event) => event.stopPropagation()}
      >
        <div className="cancel-head">
          <div>
            <span className="eyebrow">{isPartial ? "Partial seat cancellation" : "Ticket cancellation"}</span>
            <h3>Cancel {isPartial ? "selected seats" : "booking"}</h3>
          </div>
          <button type="button" className="modal-close inline" aria-label="Close" onClick={onClose}>
            <XIcon size={18} />
          </button>
        </div>

        <div className="cancel-body">
          {!computedPreview.allowed ? (
            <div className="form-error">
              <AlertIcon size={16} /> {computedPreview.disallowReason || "Cancellation is closed for this trip."}
            </div>
          ) : (
            <>
              {liveSeats.length > 1 ? (
                <div className="cancel-section">
                  <div className="cancel-section-head">
                    <strong>Select seats to cancel</strong>
                    <button
                      type="button"
                      className="link-btn"
                      onClick={() =>
                        setSelectedSeats(
                          selectedSeats.length === liveSeats.length ? [liveSeats[0].seat_id] : liveSeats.map((s) => s.seat_id),
                        )
                      }
                    >
                      {selectedSeats.length === liveSeats.length ? "Pick individual seat" : "Select all seats"}
                    </button>
                  </div>
                  <div className="cancel-seat-grid">
                    {liveSeats.map((seat) => {
                      const checked = selectedSeats.includes(seat.seat_id);
                      return (
                        <label
                          key={seat.seat_id}
                          className={`cancel-seat-option ${checked ? "is-checked" : ""}`}
                        >
                          <input
                            type="checkbox"
                            checked={checked}
                            onChange={() => toggleSeat(seat.seat_id)}
                          />
                          <div>
                            <strong>Seat {seat.label}</strong>
                            <span className="muted small">{money(seat.fare_paise)}</span>
                          </div>
                        </label>
                      );
                    })}
                  </div>
                  {isPartial ? (
                    <p className="muted small">
                      Remaining {liveSeats.length - selectedSeats.length} seat
                      {liveSeats.length - selectedSeats.length === 1 ? "" : "s"} will stay confirmed on your PNR.
                    </p>
                  ) : null}
                </div>
              ) : null}

              {computedPreview.tiers.length > 0 ? (
                <div className="cancel-section">
                  <strong>Operator cancellation slabs</strong>
                  <ul className="slab-list">
                    {computedPreview.tiers.map((tier) => {
                      const active = tier.label === computedPreview.appliedTier;
                      return (
                        <li key={tier.label} className={active ? "is-active" : ""}>
                          <span>
                            {active ? <CheckIcon size={13} /> : null} {tier.label}
                          </span>
                          <strong>{tier.refund_percent}% refund</strong>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              ) : null}

              <div className="refund-summary-box">
                <div className="fare-line">
                  <span>Seat fare ({selectedSeats.length} seat{selectedSeats.length === 1 ? "" : "s"})</span>
                  <span>{money(computedPreview.baseAmountPaise)}</span>
                </div>
                <div className="fare-line">
                  <span>Cancellation deduction ({100 - computedPreview.refundPercent}%)</span>
                  <span className="text-danger">- {money(computedPreview.feePaise)}</span>
                </div>
                <div className="fare-line total">
                  <strong>Refund to original payment method ({computedPreview.refundPercent}%)</strong>
                  <strong className="text-success">{money(computedPreview.refundAmountPaise)}</strong>
                </div>
              </div>

              <label className="field">
                <span>Reason for cancellation</span>
                <select value={reason} onChange={(e) => setReason(e.target.value)}>
                  {REASONS.map((r) => (
                    <option key={r} value={r}>
                      {r}
                    </option>
                  ))}
                </select>
              </label>
            </>
          )}

          {error ? <div className="form-error">{error}</div> : null}
        </div>

        <div className="cancel-foot">
          <button type="button" className="btn btn-ghost" onClick={onClose} disabled={submitting}>
            Keep ticket
          </button>
          {computedPreview.allowed ? (
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => void confirmCancel()}
              disabled={submitting || selectedSeats.length === 0}
            >
              {submitting
                ? "Cancelling & refunding…"
                : `Confirm cancel · Refund ${money(computedPreview.refundAmountPaise)}`}
            </button>
          ) : null}
        </div>
      </div>
    </div>
  );
}
