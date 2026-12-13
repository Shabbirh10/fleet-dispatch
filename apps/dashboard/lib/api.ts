import type {
  CreateOrderInput,
  CreateOrderResult,
  Driver,
  Identity,
  Order,
  OrderDetail,
  OrderStatus,
  UsageSummary,
} from "./types";

export const API_BASE = (
  process.env.NEXT_PUBLIC_API_URL || "http://localhost:8080"
).replace(/\/+$/, "");

export class ApiError extends Error {
  status: number;
  code: string;
  requestId?: string;

  constructor(message: string, status: number, code = "request_failed", requestId?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.requestId = requestId;
  }
}

type Query = Record<string, string | number | boolean | undefined | null>;

function withQuery(path: string, query?: Query): string {
  if (!query) return path;
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined && value !== null && value !== "") {
      params.set(key, String(value));
    }
  }
  const encoded = params.toString();
  return encoded ? `${path}?${encoded}` : path;
}

async function request<T>(
  key: string,
  path: string,
  init: { method?: string; body?: unknown; signal?: AbortSignal; headers?: Record<string, string> } = {},
): Promise<T> {
  let response: Response;
  try {
    response = await fetch(`${API_BASE}${path}`, {
      method: init.method ?? "GET",
      headers: {
        Accept: "application/json",
        "X-API-Key": key,
        ...(init.body !== undefined ? { "Content-Type": "application/json" } : {}),
        ...init.headers,
      },
      body: init.body !== undefined ? JSON.stringify(init.body) : undefined,
      signal: init.signal,
      cache: "no-store",
    });
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") throw error;
    throw new ApiError(
      `Cannot reach the API at ${API_BASE}. Check that the service is running and CORS allows this origin.`,
      0,
      "network_error",
    );
  }

  if (!response.ok) {
    let code = "request_failed";
    let message = `Request failed with status ${response.status}.`;
    let requestId: string | undefined;
    try {
      const body = (await response.json()) as {
        error?: { code?: string; message?: string; request_id?: string };
      };
      code = body.error?.code || code;
      message = body.error?.message || message;
      requestId = body.error?.request_id;
    } catch {
      // A proxy or load balancer may return a non-JSON body; keep the status message.
    }
    throw new ApiError(message, response.status, code, requestId);
  }

  if (response.status === 204) return undefined as T;
  return (await response.json()) as T;
}

export const api = {
  me(key: string, signal?: AbortSignal) {
    return request<Identity>(key, "/v1/me", { signal });
  },

  listOrders(key: string, params?: { status?: OrderStatus | ""; limit?: number; offset?: number }, signal?: AbortSignal) {
    return request<{ orders: Order[]; count: number }>(
      key,
      withQuery("/v1/orders", { status: params?.status, limit: params?.limit ?? 200, offset: params?.offset }),
      { signal },
    );
  },

  getOrder(key: string, id: string, signal?: AbortSignal) {
    return request<OrderDetail>(key, `/v1/orders/${id}`, { signal });
  },

  createOrder(key: string, input: CreateOrderInput, idempotencyKey: string, signal?: AbortSignal) {
    return request<CreateOrderResult>(key, "/v1/orders", {
      method: "POST",
      body: input,
      signal,
      headers: { "Idempotency-Key": idempotencyKey },
    });
  },

  transition(key: string, id: string, to: OrderStatus, reason?: string) {
    return request<{ order: Order }>(key, `/v1/orders/${id}/transition`, {
      method: "POST",
      body: { to, reason: reason ?? "" },
    });
  },

  listDrivers(key: string, status?: string, signal?: AbortSignal) {
    return request<{ drivers: Driver[]; count: number }>(
      key,
      withQuery("/v1/drivers", { status }),
      { signal },
    );
  },

  usage(key: string, day?: string, signal?: AbortSignal) {
    return request<UsageSummary>(key, withQuery("/v1/usage", { day }), { signal });
  },
};

export function liveSocketURL(key: string, orderId?: string): string {
  const url = new URL(API_BASE);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  url.pathname = "/v1/ws/track";
  url.search = "";
  url.searchParams.set("token", key);
  if (orderId) url.searchParams.set("order_id", orderId);
  return url.toString();
}
