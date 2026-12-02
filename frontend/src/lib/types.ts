export type Role = "user" | "admin";
export type TripStatus = "SCHEDULED" | "OPEN" | "COMPLETE" | "CLOSED";
export type SeatStatus = "AVAILABLE" | "HELD" | "SOLD";
export type BookingState =
  | "QUEUED"
  | "WAITING"
  | "SEAT_HELD"
  | "PAYMENT_PENDING"
  | "CONFIRMED"
  | "FAILED"
  | "EXPIRED"
  | "SOLD_OUT"
  | "CANCELLED";

export interface User {
  id: string;
  email: string;
  full_name: string;
  phone: string;
  role: Role;
  max_seats_per_booking: number;
  created_at: string;
}

export interface AuthResponse {
  token: string;
  expires_at: string;
  user: User;
}

export interface Trip {
  id: string;
  route_id: string;
  bus_id: string;
  departure_at: string;
  arrival_at: string;
  sale_open_at: string;
  base_fare_paise: number;
  status: TripStatus;
  hold_ttl_seconds: number;
  max_seats_per_user: number;
  total_seats: number;
  origin_city: string;
  destination_city: string;
  duration_minutes: number;
  distance_km: number;
  bus_name: string;
  bus_type: string;
  operator_name: string;
  amenities: string[] | null;
  available_seats: number;
  held_seats: number;
  sold_seats: number;
}

export interface Seat {
  id: string;
  label: string;
  deck: "LOWER" | "UPPER";
  row: number;
  col: number;
  seat_type: "SEATER" | "SLEEPER";
  fare_paise: number;
  status: SeatStatus;
  hold_expires_at?: string | null;
}

export interface Booking {
  id: string;
  trip_id: string;
  user_id: string;
  state: BookingState;
  seat_count: number;
  requested_seat_ids: string[];
  amount_paise: number;
  queue_token: number;
  lb_timestamp_ns?: number;
  request_timestamp?: string;
  idempotency_key: string;
  hold_expires_at?: string | null;
  failure_code?: string;
  created_at: string;
  updated_at: string;
  confirmed_at?: string | null;
}

export interface BookedSeat {
  seat_id: string;
  label: string;
  fare_paise: number;
}

export interface Payment {
  id: string;
  booking_id: string;
  gateway: string;
  gateway_order_id: string;
  gateway_payment_id?: string;
  amount_paise: number;
  currency: string;
  status: "CREATED" | "PENDING" | "SUCCESS" | "FAILED" | "REFUNDED";
  attempts: number;
  failure_reason?: string;
  created_at: string;
}

export interface Refund {
  id: string;
  booking_id: string;
  payment_id: string;
  gateway: string;
  gateway_refund_id?: string;
  amount_paise: number;
  reason: string;
  status: "PENDING" | "PROCESSED" | "FAILED";
  created_at: string;
}

export interface Ticket {
  pnr: string;
  booking_id: string;
  passenger: string;
  operator: string;
  bus_name: string;
  bus_type: string;
  origin: string;
  destination: string;
  departure_at: string;
  arrival_at: string;
  seats: string[];
  amount_paise: number;
  issued_at: string;
}

export interface BookingView {
  booking: Booking;
  trip?: Trip;
  seats: BookedSeat[];
  payment?: Payment;
  refund?: Refund;
  ticket?: Ticket;
}

export interface QueueStatus {
  trip_id: string;
  booking_id?: string;
  state: BookingState | "";
  position: number;
  waiting_ahead: number;
  waiting_total: number;
  admitted_slots: number;
  eta_seconds: number;
  queue_token: number;
  lb_timestamp_ns?: number;
  request_timestamp?: string;
  seat_count: number;
  seats?: BookedSeat[];
  hold_expires_at?: string | null;
  idempotency_key?: string;
  amount_paise: number;
  seat_capacity: number;
  seat_sold: number;
  seat_held: number;
  seat_available: number;
  trip?: Trip;
}

export interface CheckoutConfig {
  type: "hosted" | "razorpay" | "stripe";
  gateway: string;
  checkout_url?: string;
  key_id?: string;
  order_id: string;
  amount_paise: number;
  currency: string;
  name?: string;
  description?: string;
  prefill?: Record<string, string>;
  notes?: Record<string, string>;
  theme_color?: string;
}

export interface CheckoutSession {
  booking: Booking;
  payment: Payment;
  checkout: CheckoutConfig;
}

export interface TripMetrics {
  trip_id: string;
  total_seats: number;
  sold_seats: number;
  held_seats: number;
  available_seats: number;
  waiting: number;
  admitted: number;
  promotions: number;
  confirmed_bookings: number;
  failed_bookings: number;
  expired_bookings: number;
  sold_out_users: number;
  avg_hold_seconds: number;
  revenue_paise: number;
  payment_attempts: number;
  payment_success: number;
}

export interface PlatformMetrics {
  open_trips: number;
  scheduled_trips: number;
  users: number;
  bookings: number;
  confirmed: number;
  revenue_paise: number;
  payment_success: number;
  payment_failed: number;
  pending_refunds: number;
  webhooks_received: number;
  outbox_backlog: number;
  bookings_by_state: Record<string, number>;
}

export interface NotificationItem {
  id: number;
  type: string;
  title: string;
  body: string;
  created_at: string;
  read_at?: string | null;
}

export interface Meta {
  service: string;
  gateway: string;
  dev_mode: boolean;
  hold_ttl: number;
  max_seats: number;
  server_time: string;
}
