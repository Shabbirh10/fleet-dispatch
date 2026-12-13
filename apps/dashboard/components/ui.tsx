import type { ReactNode } from "react";
import {
  driverStatusLabel,
  driverTone,
  orderStatusLabel,
  orderTone,
} from "@/lib/format";
import type { DriverStatus, OrderStatus } from "@/lib/types";

export function Mark({ className = "h-7 w-7" }: { className?: string }) {
  return (
    <svg viewBox="0 0 64 64" fill="none" aria-hidden="true" className={className}>
      <rect width="64" height="64" rx="6" fill="#0F2938" />
      <path
        d="M32 8L43.3 27.6L55 32L43.3 36.4L32 56L20.7 36.4L9 32L20.7 27.6L32 8Z"
        fill="#F5A623"
      />
      <circle cx="32" cy="32" r="5.5" fill="#06131D" />
    </svg>
  );
}

export function Wordmark({ compact = false }: { compact?: boolean }) {
  return (
    <div className="flex items-center gap-2.5">
      <Mark className="h-8 w-8" />
      <div className="leading-none">
        <div className="font-display text-[22px] font-semibold tracking-tight text-ink">Waypoint</div>
        {!compact && <div className="mt-1 text-[11px] text-muted">Fleet operations</div>}
      </div>
    </div>
  );
}

export function StatusPill({ status }: { status: OrderStatus }) {
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-[2px] border px-2 py-0.5 text-[11px] font-medium ${orderTone(status)}`}>
      <span className="h-1.5 w-1.5 rounded-full bg-current" />
      {orderStatusLabel(status)}
    </span>
  );
}

export function DriverPill({ status }: { status: DriverStatus }) {
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-[2px] border px-2 py-0.5 text-[11px] font-medium ${driverTone(status)}`}>
      <span className="h-1.5 w-1.5 rounded-full bg-current" />
      {driverStatusLabel(status)}
    </span>
  );
}

export function SectionHeading({
  title,
  detail,
  action,
}: {
  title: string;
  detail?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-end justify-between gap-3">
      <div>
        <h2 className="font-display text-[26px] font-semibold leading-none tracking-tight text-ink">{title}</h2>
        {detail && <div className="mt-1.5 text-sm text-muted">{detail}</div>}
      </div>
      {action}
    </div>
  );
}

export function KpiCell({
  label,
  value,
  hint,
  tone = "text-ink",
}: {
  label: string;
  value: ReactNode;
  hint?: string;
  tone?: string;
}) {
  return (
    <div className="px-4 py-3.5">
      <div className="label">{label}</div>
      <div className={`mt-1.5 font-display text-[34px] font-semibold leading-none tabular-nums tracking-tight ${tone}`}>
        {value}
      </div>
      {hint && <div className="mt-1 text-[11px] text-muted">{hint}</div>}
    </div>
  );
}

export function Spinner({ className = "h-4 w-4" }: { className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={`inline-block animate-spin rounded-full border-2 border-current border-t-transparent ${className}`}
    />
  );
}

export function EmptyState({ title, detail }: { title: string; detail: string }) {
  return (
    <div className="flex min-h-[160px] flex-col items-center justify-center px-6 py-10 text-center">
      <div className="mb-3 flex h-10 w-10 items-center justify-center border border-line text-muted">
        <svg viewBox="0 0 24 24" className="h-5 w-5" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true">
          <circle cx="12" cy="12" r="8" />
          <path d="M12 8v4l2.5 2.5" />
        </svg>
      </div>
      <div className="text-sm font-medium text-ink">{title}</div>
      <p className="mt-1 max-w-sm text-sm text-muted">{detail}</p>
    </div>
  );
}

export function ErrorNote({ children }: { children: ReactNode }) {
  return (
    <div className="border border-coral/40 bg-coral/10 px-3 py-2 text-sm text-coral" role="alert">
      {children}
    </div>
  );
}
