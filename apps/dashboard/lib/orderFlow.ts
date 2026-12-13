import type { OrderStatus } from "./types";

export interface TransitionAction {
  to: OrderStatus;
  label: string;
  danger?: boolean;
  requireReason?: boolean;
}

const actions: Record<OrderStatus, TransitionAction[]> = {
  CREATED: [
    { to: "SEARCHING", label: "Start searching" },
    { to: "CANCELLED", label: "Cancel order", danger: true, requireReason: true },
  ],
  // Assignment is owned by the dispatch engine; the console never fakes it.
  SEARCHING: [{ to: "CANCELLED", label: "Cancel order", danger: true, requireReason: true }],
  ASSIGNED: [
    { to: "PICKED_UP", label: "Mark picked up" },
    { to: "CANCELLED", label: "Cancel order", danger: true, requireReason: true },
  ],
  PICKED_UP: [
    { to: "IN_TRANSIT", label: "Start trip" },
    { to: "CANCELLED", label: "Cancel order", danger: true, requireReason: true },
  ],
  IN_TRANSIT: [{ to: "COMPLETED", label: "Complete trip" }],
  COMPLETED: [],
  CANCELLED: [],
};

export function transitionsFor(status: OrderStatus): TransitionAction[] {
  return actions[status] ?? [];
}

export const statusGroups = [
  { id: "all", label: "All", statuses: [] as OrderStatus[] },
  { id: "waiting", label: "Waiting", statuses: ["CREATED", "SEARCHING"] as OrderStatus[] },
  { id: "assigned", label: "Assigned", statuses: ["ASSIGNED", "PICKED_UP", "IN_TRANSIT"] as OrderStatus[] },
  { id: "closed", label: "Closed", statuses: ["COMPLETED", "CANCELLED"] as OrderStatus[] },
];

export function matchesGroup(status: OrderStatus, groupId: string): boolean {
  const group = statusGroups.find((candidate) => candidate.id === groupId);
  if (!group || group.statuses.length === 0) return true;
  return group.statuses.includes(status);
}
