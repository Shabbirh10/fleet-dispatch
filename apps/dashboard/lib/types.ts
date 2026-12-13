export type Role = "admin" | "dispatcher" | "driver" | "viewer";

export interface Point {
  lat: number;
  lng: number;
}

export interface Identity {
  tenant_id: string;
  tenant_slug: string;
  role: Role;
  driver_id: string;
  key_id: string;
  auth_method: string;
  rate_limit: number;
  can_dispatch: boolean;
  can_administer: boolean;
}

export type OrderStatus =
  | "CREATED"
  | "SEARCHING"
  | "ASSIGNED"
  | "PICKED_UP"
  | "IN_TRANSIT"
  | "COMPLETED"
  | "CANCELLED";

export interface Order {
  id: string;
  tenant_id: string;
  external_ref?: string;
  customer_name: string;
  customer_phone?: string;
  status: OrderStatus;
  pickup: Point;
  dropoff: Point;
  pickup_address?: string;
  dropoff_address?: string;
  distance_meters: number;
  eta_seconds: number;
  surge_multiplier: number;
  fare_cents: number;
  assigned_driver_id?: string;
  dispatch_attempts: number;
  version: number;
  cancel_reason?: string;
  created_at: string;
  updated_at: string;
  assigned_at?: string;
  picked_up_at?: string;
  completed_at?: string;
  cancelled_at?: string;
}

export type DriverStatus = "available" | "busy" | "offline";

export interface Driver {
  id: string;
  tenant_id: string;
  name: string;
  phone: string;
  vehicle_type: string;
  status: DriverStatus;
  last_lat?: number;
  last_lng?: number;
  last_heading?: number;
  last_speed_mps?: number;
  last_ping_at?: string;
  created_at: string;
  updated_at: string;
}

export interface OrderEvent {
  id: string;
  tenant_id: string;
  order_id: string;
  from_status?: OrderStatus;
  to_status: OrderStatus;
  actor_role: Role;
  actor_id: string;
  metadata?: Record<string, unknown>;
  created_at: string;
}

export interface RoutePoint {
  lat: number;
  lng: number;
  heading: number;
  speed: number;
  timestamp: string;
}

export interface OrderDetail {
  order: Order;
  events: OrderEvent[];
  route: RoutePoint[];
}

export interface UsagePricing {
  base_fare_cents: number;
  per_km_cents: number;
  per_min_cents: number;
  per_dispatch_cents: number;
  per_ping_cents: number;
}

export interface UsageSummary {
  tenant_id: string;
  day: string;
  metrics: Record<string, number>;
  active_drivers: number;
  pricing: UsagePricing;
  estimated_cents: number;
}

export interface LiveEvent {
  type: string;
  tenant_id: string;
  order_id?: string;
  driver_id?: string;
  data?: Record<string, unknown>;
  ts: string;
}

export interface CreateOrderInput {
  customer_name: string;
  customer_phone?: string;
  pickup: Point;
  dropoff: Point;
  pickup_address?: string;
  dropoff_address?: string;
  external_ref?: string;
}

export interface CreateOrderResult {
  order: Order;
  matched: boolean;
}
