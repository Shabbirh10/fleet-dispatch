"use client";

import L from "leaflet";
import { useEffect, useMemo, useState } from "react";
import { MapContainer, Marker, Polyline, TileLayer, Tooltip, useMap } from "react-leaflet";
import {
  coordinate,
  driverStatusLabel,
  orderStatusLabel,
  relativeTime,
  shortId,
} from "@/lib/format";
import type { Driver, Order, Point } from "@/lib/types";
import { DriverPill } from "./ui";

interface Props {
  drivers: Driver[];
  orders: Order[];
  selectedOrderId?: string;
  onSelectOrder: (orderId: string) => void;
}

const FALLBACK: Point = { lat: 25.2048, lng: 55.2708 };
const toneFor = (status: Order["status"]) => {
  switch (status) {
    case "SEARCHING":
    case "CREATED":
      return "#F5A623";
    case "ASSIGNED":
      return "#6FB6E0";
    case "PICKED_UP":
    case "IN_TRANSIT":
      return "#55D6A9";
    default:
      return "#89A4B2";
  }
};

function AutoFit({ location, selected }: { location: Point; selected?: Point }) {
  const map = useMap();
  useEffect(() => {
    if (selected) {
      map.flyTo([selected.lat, selected.lng], Math.max(map.getZoom(), 14), { duration: 0.45 });
      return;
    }
    map.setView([location.lat, location.lng], 12);
  }, [map, location, selected]);
  return null;
}

function driverIcon(driver: Driver) {
  const status = driver.status;
  const heading = Number.isFinite(driver.last_heading) ? driver.last_heading : 0;
  return L.divIcon({
    className: "waypoint-map-icon",
    html: `<span class="waypoint-driver-pin ${status}"><span style="transform:rotate(${heading}deg)">▲</span></span>`,
    iconSize: [28, 28],
    iconAnchor: [14, 14],
  });
}

function orderIcon(order: Order, selected: boolean) {
  return L.divIcon({
    className: "waypoint-map-icon",
    html: `<span class="waypoint-order-pin${selected ? " selected" : ""}" style="--order-color:${toneFor(order.status)}"><span></span></span>`,
    iconSize: [28, 28],
    iconAnchor: [14, 14],
  });
}

export default function BoardMap({ drivers, orders, selectedOrderId, onSelectOrder }: Props) {
  const [showOffline, setShowOffline] = useState(true);
  const [focusedDriverId, setFocusedDriverId] = useState<string | null>(null);
  const activeOrders = useMemo(
    () => orders.filter((order) => order.status !== "COMPLETED" && order.status !== "CANCELLED"),
    [orders],
  );
  const visibleDrivers = useMemo(
    () => drivers.filter((driver) => showOffline || driver.status !== "offline"),
    [drivers, showOffline],
  );
  const selectedOrder = activeOrders.find((order) => order.id === selectedOrderId);
  const focusedDriver = drivers.find((driver) => driver.id === focusedDriverId);
  const focusPoint = selectedOrder?.pickup;

  return (
    <div>
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line-soft px-4 py-2 text-[11px] text-muted">
        <span>{visibleDrivers.length} of {drivers.length} drivers · {activeOrders.length} active orders</span>
        <button
          type="button"
          onClick={() => setShowOffline((value) => !value)}
          className={`chip ${showOffline ? "chip-active" : ""}`}
          aria-pressed={showOffline}
        >
          {showOffline ? "Offline shown" : "Offline hidden"}
        </button>
      </div>

      <MapContainer center={[FALLBACK.lat, FALLBACK.lng]} zoom={12} scrollWheelZoom className="waypoint-live-map">
        <TileLayer
          attribution='Tiles &copy; <a href="https://www.esri.com/">Esri</a> — Sources: Esri, HERE, Garmin, OpenStreetMap contributors, and the GIS user community'
          url="https://server.arcgisonline.com/ArcGIS/rest/services/World_Street_Map/MapServer/tile/{z}/{y}/{x}"
          maxZoom={18}
        />
        <AutoFit location={FALLBACK} selected={focusPoint} />

        {activeOrders.map((order) => (
          <Polyline
            key={`route-${order.id}`}
            positions={[
              [order.pickup.lat, order.pickup.lng],
              [order.dropoff.lat, order.dropoff.lng],
            ]}
            pathOptions={{
              color: toneFor(order.status),
              weight: order.id === selectedOrderId ? 3 : 2,
              opacity: order.id === selectedOrderId ? 0.9 : 0.48,
              dashArray: order.status === "SEARCHING" || order.status === "CREATED" ? "7 7" : undefined,
            }}
            eventHandlers={{ click: () => onSelectOrder(order.id) }}
          />
        ))}

        {visibleDrivers.map((driver) => {
          if (driver.last_lat === undefined || driver.last_lng === undefined) return null;
          return (
            <Marker
              key={driver.id}
              position={[driver.last_lat, driver.last_lng]}
              icon={driverIcon(driver)}
              eventHandlers={{ click: () => { setFocusedDriverId(driver.id); onSelectOrder(""); } }}
            >
              <Tooltip direction="top" offset={[0, -12]}>
                <strong>{driver.name}</strong><br />{driverStatusLabel(driver.status)} · {relativeTime(driver.last_ping_at)}
              </Tooltip>
            </Marker>
          );
        })}

        {activeOrders.map((order) => (
          <Marker
            key={order.id}
            position={[order.pickup.lat, order.pickup.lng]}
            icon={orderIcon(order, order.id === selectedOrderId)}
            eventHandlers={{ click: () => { setFocusedDriverId(null); onSelectOrder(order.id); } }}
          >
            <Tooltip direction="top" offset={[0, -12]}>
              <strong>{order.customer_name}</strong><br />{orderStatusLabel(order.status)} · {shortId(order.id)}
            </Tooltip>
          </Marker>
        ))}
      </MapContainer>

      <div className="flex min-h-[46px] flex-wrap items-center justify-between gap-3 border-t border-line px-4 py-2.5 text-xs text-muted">
        {focusedDriver ? (
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
            <span className="font-medium text-ink">{focusedDriver.name}</span>
            <DriverPill status={focusedDriver.status} />
            <span>{coordinate(focusedDriver.last_lat, focusedDriver.last_lng)}</span>
            <span>Ping {relativeTime(focusedDriver.last_ping_at)}</span>
            <span className="capitalize">{focusedDriver.vehicle_type}</span>
          </div>
        ) : (
          <span>Select a driver for its position, or an order to open its detail.</span>
        )}
        <span className="text-[11px]">OpenStreetMap · WGS84 · straight-line trip preview</span>
      </div>
    </div>
  );
}
