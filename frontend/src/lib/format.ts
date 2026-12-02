import type { BookingState, TripStatus } from "./types";

export function money(paise: number): string {
  return `₹${(paise / 100).toLocaleString("en-IN", {
    minimumFractionDigits: 0,
    maximumFractionDigits: 2,
  })}`;
}

export function dateTime(value: string): string {
  const d = new Date(value);
  return d.toLocaleString("en-IN", {
    weekday: "short",
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
    hour12: true,
  });
}

export function dateOnly(value: string): string {
  return new Date(value).toLocaleDateString("en-IN", {
    weekday: "short",
    day: "numeric",
    month: "short",
    year: "numeric",
  });
}

export function timeOnly(value: string): string {
  return new Date(value).toLocaleTimeString("en-IN", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: true,
  });
}

export function isoDate(offsetDays = 0): string {
  const d = new Date();
  d.setDate(d.getDate() + offsetDays);
  const year = d.getFullYear();
  const month = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${year}-${month}-${day}`;
}

export function duration(minutes: number): string {
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  if (h === 0) return `${m}m`;
  return m === 0 ? `${h}h` : `${h}h ${m}m`;
}

export function waitTime(seconds: number): string {
  if (seconds <= 0) return "—";
  if (seconds < 60) return `${Math.round(seconds)}s`;
  const m = Math.round(seconds / 60);
  if (m < 60) return `${m} min`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}

export function remainingSeconds(iso?: string | null): number {
  if (!iso) return 0;
  return Math.max(0, Math.floor((new Date(iso).getTime() - Date.now()) / 1000));
}

export function clock(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const m = Math.floor(s / 60);
  const r = s % 60;
  return `${String(m).padStart(2, "0")}:${String(r).padStart(2, "0")}`;
}

const bookingLabels: Record<BookingState, string> = {
  QUEUED: "In the queue",
  WAITING: "Waiting",
  SEAT_HELD: "Seats held",
  PAYMENT_PENDING: "Payment pending",
  CONFIRMED: "Confirmed",
  FAILED: "Payment failed",
  EXPIRED: "Hold expired",
  SOLD_OUT: "Sold out",
  CANCELLED: "Cancelled",
};

export function bookingLabel(state: BookingState | ""): string {
  if (!state) return "Not in queue";
  return bookingLabels[state] ?? state;
}

export type Tone = "neutral" | "info" | "warn" | "success" | "danger";

export function bookingTone(state: BookingState | ""): Tone {
  switch (state) {
    case "SEAT_HELD":
    case "PAYMENT_PENDING":
      return "warn";
    case "CONFIRMED":
      return "success";
    case "FAILED":
    case "EXPIRED":
    case "CANCELLED":
      return "danger";
    case "WAITING":
    case "QUEUED":
      return "info";
    default:
      return "neutral";
  }
}

export function tripLabel(status: TripStatus): string {
  switch (status) {
    case "OPEN":
      return "On sale";
    case "SCHEDULED":
      return "Opens soon";
    case "COMPLETE":
      return "Sold out";
    default:
      return "Closed";
  }
}

export function busTypeLabel(type: string): string {
  return type
    .split("_")
    .map((part) => (part === "AC" ? "A/C" : part.charAt(0) + part.slice(1).toLowerCase()))
    .join(" ");
}

export function initials(name: string): string {
  return name
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("");
}
