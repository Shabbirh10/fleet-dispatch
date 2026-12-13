import type { DriverStatus, OrderStatus } from "./types";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

export function relativeTime(value?: string | null, now = Date.now()): string {
  if (!value) return "never";
  const then = new Date(value).getTime();
  if (Number.isNaN(then)) return "unknown";
  const delta = now - then;
  if (delta < 0) {
    const ahead = Math.abs(delta);
    if (ahead < MINUTE) return "now";
    if (ahead < HOUR) return `in ${Math.round(ahead / MINUTE)}m`;
    return `in ${Math.round(ahead / HOUR)}h`;
  }
  if (delta < 15_000) return "just now";
  if (delta < MINUTE) return `${Math.floor(delta / 1000)}s ago`;
  if (delta < HOUR) return `${Math.floor(delta / MINUTE)}m ago`;
  if (delta < DAY) return `${Math.floor(delta / HOUR)}h ago`;
  return `${Math.floor(delta / DAY)}d ago`;
}

export function clockTime(value: string): string {
  return new Date(value).toLocaleTimeString([], {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

export function dayLabel(value: string): string {
  const date = new Date(`${value}T12:00:00`);
  return date.toLocaleDateString([], { month: "short", day: "numeric", year: "numeric" });
}

export function money(cents: number): string {
  return (cents / 100).toLocaleString([], {
    style: "currency",
    currency: "USD",
    maximumFractionDigits: 2,
  });
}

export function distance(meters: number): string {
  if (!Number.isFinite(meters) || meters <= 0) return "—";
  if (meters < 1000) return `${Math.round(meters)} m`;
  return `${(meters / 1000).toFixed(1)} km`;
}

export function duration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "—";
  if (seconds < 60) return `${Math.round(seconds)}s`;
  const minutes = Math.floor(seconds / 60);
  const remainder = Math.round(seconds % 60);
  return remainder ? `${minutes}m ${remainder}s` : `${minutes}m`;
}

export function shortId(id?: string | null, length = 8): string {
  if (!id) return "—";
  return id.slice(0, length);
}

export function coordinate(lat?: number, lng?: number): string {
  if (lat === undefined || lng === undefined) return "No fix";
  return `${lat.toFixed(4)}, ${lng.toFixed(4)}`;
}

export function orderStatusLabel(status: OrderStatus): string {
  switch (status) {
    case "CREATED":
      return "Created";
    case "SEARCHING":
      return "Searching";
    case "ASSIGNED":
      return "Assigned";
    case "PICKED_UP":
      return "Picked up";
    case "IN_TRANSIT":
      return "In transit";
    case "COMPLETED":
      return "Completed";
    case "CANCELLED":
      return "Cancelled";
  }
}

export function driverStatusLabel(status: DriverStatus): string {
  switch (status) {
    case "available":
      return "Available";
    case "busy":
      return "On a trip";
    case "offline":
      return "Offline";
  }
}

export function orderTone(status: OrderStatus): string {
  switch (status) {
    case "CREATED":
    case "SEARCHING":
      return "text-signal border-signal/50 bg-signal/10";
    case "ASSIGNED":
      return "text-sky border-sky/50 bg-sky/10";
    case "PICKED_UP":
    case "IN_TRANSIT":
      return "text-mint border-mint/50 bg-mint/10";
    case "COMPLETED":
      return "text-muted border-line bg-raised";
    case "CANCELLED":
      return "text-coral border-coral/50 bg-coral/10";
  }
}

export function driverTone(status: DriverStatus): string {
  switch (status) {
    case "available":
      return "text-mint border-mint/50 bg-mint/10";
    case "busy":
      return "text-sky border-sky/50 bg-sky/10";
    case "offline":
      return "text-muted border-line bg-raised";
  }
}

export function driverDot(status: DriverStatus): string {
  switch (status) {
    case "available":
      return "bg-mint";
    case "busy":
      return "bg-sky";
    case "offline":
      return "bg-muted";
  }
}

export function isOpen(status: OrderStatus): boolean {
  return status !== "COMPLETED" && status !== "CANCELLED";
}

export function isWaiting(status: OrderStatus): boolean {
  return status === "CREATED" || status === "SEARCHING";
}

export function isMoving(status: OrderStatus): boolean {
  return status === "ASSIGNED" || status === "PICKED_UP" || status === "IN_TRANSIT";
}

export function todayUTC(): string {
  return new Date().toISOString().slice(0, 10);
}

export function compactNumber(value: number): string {
  return new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 }).format(value);
}

export function eventLabel(type: string): string {
  switch (type) {
    case "driver.location":
      return "Driver ping";
    case "driver.offline":
      return "Driver offline";
    case "order.created":
      return "Order placed";
    case "order.assigned":
      return "Driver assigned";
    case "order.updated":
      return "Order updated";
    default:
      return type.replaceAll(".", " ");
  }
}
