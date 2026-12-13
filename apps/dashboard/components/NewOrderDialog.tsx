"use client";

import { useEffect, useMemo, useState } from "react";
import { ApiError, api } from "@/lib/api";
import type { CreateOrderInput, CreateOrderResult, Point } from "@/lib/types";
import { ErrorNote, Spinner } from "./ui";

interface Props {
  apiKey: string;
  center: Point;
  onClose: () => void;
  onCreated: (result: CreateOrderResult) => void;
}

interface FormState {
  customer_name: string;
  customer_phone: string;
  external_ref: string;
  pickup_address: string;
  dropoff_address: string;
  pickup_lat: string;
  pickup_lng: string;
  dropoff_lat: string;
  dropoff_lng: string;
}

export default function NewOrderDialog({ apiKey, center, onClose, onCreated }: Props) {
  const initial = useMemo<FormState>(
    () => ({
      customer_name: "",
      customer_phone: "",
      external_ref: "",
      pickup_address: "Market St & 5th St",
      dropoff_address: "Marina District",
      pickup_lat: center.lat.toFixed(5),
      pickup_lng: center.lng.toFixed(5),
      dropoff_lat: (center.lat + 0.025).toFixed(5),
      dropoff_lng: (center.lng + 0.012).toFixed(5),
    }),
    [center],
  );

  const [form, setForm] = useState<FormState>(initial);
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [idempotencyKey] = useState(() => crypto.randomUUID());

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !submitting) onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, submitting]);

  const update = (field: keyof FormState) => (event: React.ChangeEvent<HTMLInputElement>) => {
    setForm((current) => ({ ...current, [field]: event.target.value }));
  };

  const submit = async (event: React.FormEvent) => {
    event.preventDefault();
    const name = form.customer_name.trim();
    if (!name) {
      setError("A customer name is required.");
      return;
    }

    const pickup = parsePoint(form.pickup_lat, form.pickup_lng);
    const dropoff = parsePoint(form.dropoff_lat, form.dropoff_lng);
    if (!pickup || !dropoff) {
      setError("Pickup and dropoff need valid coordinates within latitude ±90 and longitude ±180.");
      return;
    }

    const input: CreateOrderInput = {
      customer_name: name,
      customer_phone: form.customer_phone.trim() || undefined,
      external_ref: form.external_ref.trim() || undefined,
      pickup,
      dropoff,
      pickup_address: form.pickup_address.trim() || undefined,
      dropoff_address: form.dropoff_address.trim() || undefined,
    };

    setSubmitting(true);
    setError("");
    try {
      const result = await api.createOrder(apiKey, input, idempotencyKey);
      onCreated(result);
    } catch (caught) {
      if (caught instanceof ApiError) {
        setError(
          caught.status === 409
            ? "That idempotency key was already used for a different order. Close and try again."
            : caught.message,
        );
      } else {
        setError("The order could not be created.");
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-base/80 px-4 py-8 backdrop-blur-[2px] sm:items-center">
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="new-order-title"
        className="w-full max-w-2xl border border-line bg-surface shadow-panel"
      >
        <div className="flex items-start justify-between gap-4 border-b border-line px-5 py-4">
          <div>
            <h2 id="new-order-title" className="font-display text-[26px] font-semibold leading-none tracking-tight">
              New dispatch
            </h2>
            <p className="mt-1.5 text-sm text-muted">
              The engine inserts the order, searches the pickup radius, and assigns the nearest
              available driver.
            </p>
          </div>
          <button type="button" onClick={onClose} className="btn-ghost px-2.5 py-1.5 text-xs" disabled={submitting}>
            Close
          </button>
        </div>

        <form onSubmit={submit} className="space-y-5 px-5 py-5">
          <div className="grid gap-4 sm:grid-cols-2">
            <div>
              <label htmlFor="customer" className="label mb-1.5 block">
                Customer name
              </label>
              <input
                id="customer"
                value={form.customer_name}
                onChange={update("customer_name")}
                className="field"
                placeholder="Ada Lovelace"
                autoFocus
                required
              />
            </div>
            <div>
              <label htmlFor="phone" className="label mb-1.5 block">
                Phone
              </label>
              <input
                id="phone"
                value={form.customer_phone}
                onChange={update("customer_phone")}
                className="field"
                placeholder="+14155550123"
                inputMode="tel"
              />
            </div>
          </div>

          <fieldset className="border border-line px-4 py-4">
            <legend className="px-2 text-xs font-medium text-ink">Pickup</legend>
            <div className="grid gap-3 sm:grid-cols-[1fr_120px_120px]">
              <div>
                <label htmlFor="pickup-address" className="label mb-1.5 block">
                  Address
                </label>
                <input
                  id="pickup-address"
                  value={form.pickup_address}
                  onChange={update("pickup_address")}
                  className="field"
                />
              </div>
              <div>
                <label htmlFor="pickup-lat" className="label mb-1.5 block">
                  Latitude
                </label>
                <input
                  id="pickup-lat"
                  value={form.pickup_lat}
                  onChange={update("pickup_lat")}
                  className="field font-mono text-xs"
                  inputMode="decimal"
                />
              </div>
              <div>
                <label htmlFor="pickup-lng" className="label mb-1.5 block">
                  Longitude
                </label>
                <input
                  id="pickup-lng"
                  value={form.pickup_lng}
                  onChange={update("pickup_lng")}
                  className="field font-mono text-xs"
                  inputMode="decimal"
                />
              </div>
            </div>
          </fieldset>

          <fieldset className="border border-line px-4 py-4">
            <legend className="px-2 text-xs font-medium text-ink">Dropoff</legend>
            <div className="grid gap-3 sm:grid-cols-[1fr_120px_120px]">
              <div>
                <label htmlFor="dropoff-address" className="label mb-1.5 block">
                  Address
                </label>
                <input
                  id="dropoff-address"
                  value={form.dropoff_address}
                  onChange={update("dropoff_address")}
                  className="field"
                />
              </div>
              <div>
                <label htmlFor="dropoff-lat" className="label mb-1.5 block">
                  Latitude
                </label>
                <input
                  id="dropoff-lat"
                  value={form.dropoff_lat}
                  onChange={update("dropoff_lat")}
                  className="field font-mono text-xs"
                  inputMode="decimal"
                />
              </div>
              <div>
                <label htmlFor="dropoff-lng" className="label mb-1.5 block">
                  Longitude
                </label>
                <input
                  id="dropoff-lng"
                  value={form.dropoff_lng}
                  onChange={update("dropoff_lng")}
                  className="field font-mono text-xs"
                  inputMode="decimal"
                />
              </div>
            </div>
          </fieldset>

          <div>
            <label htmlFor="external-ref" className="label mb-1.5 block">
              Reference (optional)
            </label>
            <input
              id="external-ref"
              value={form.external_ref}
              onChange={update("external_ref")}
              className="field max-w-xs"
              placeholder="ticket-2041"
            />
          </div>

          {error && <ErrorNote>{error}</ErrorNote>}

          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-4">
            <p className="max-w-sm text-[11px] leading-5 text-muted">
              Uses an idempotency key for safe retries. If no driver is in range, the order stays
              searching and the worker retries with backoff.
            </p>
            <div className="flex gap-2">
              <button type="button" className="btn-ghost" onClick={onClose} disabled={submitting}>
                Cancel
              </button>
              <button type="submit" className="btn-primary" disabled={submitting}>
                {submitting && <Spinner />}
                {submitting ? "Dispatching" : "Create and dispatch"}
              </button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}

function parsePoint(latRaw: string, lngRaw: string): Point | null {
  const lat = Number(latRaw);
  const lng = Number(lngRaw);
  if (!Number.isFinite(lat) || !Number.isFinite(lng)) return null;
  if (Math.abs(lat) > 90 || Math.abs(lng) > 180) return null;
  return { lat, lng };
}
