import type { ApiClient, WriteOptions } from "./client";
import { ApiError, errorFromBody, networkError } from "./errors";
import type { TransactionQuery } from "./types";

type Fetch = (input: string, init: RequestInit) => Promise<Response>;

export type HttpClientOptions = {
  fetch?: Fetch;
  baseUrl?: string;
  // A stalled mobile request must not leave a form stuck on "Saving…" forever.
  timeoutMs?: number;
};

const enc = encodeURIComponent;

// The query string of a cursor-paged record list. page=cursor always opts in, so the answer
// is a page object even without filters; empty filters are left out.
export function transactionQuery(query: TransactionQuery) {
  const params = new URLSearchParams({ page: "cursor", limit: String(query.limit) });
  if (query.cursor) params.set("cursor", query.cursor);
  for (const name of ["wallet_id", "kind", "category_id", "from", "to"] as const) {
    const value = query[name];
    if (value) params.set(name, value);
  }
  if (query.include_voided) params.set("include_voided", "true");
  return params.toString();
}

export function createHttpClient(options: HttpClientOptions = {}): ApiClient {
  const doFetch: Fetch = options.fetch ?? ((input, init) => fetch(input, init));
  const baseUrl = options.baseUrl ?? "/api/v1";
  const timeoutMs = options.timeoutMs ?? 20_000;

  async function request<T>(
    method: string,
    path: string,
    body?: unknown,
    write?: WriteOptions,
  ): Promise<T> {
    const controller = new AbortController();
    let timedOut = false;
    const timer = setTimeout(() => {
      timedOut = true;
      controller.abort();
    }, timeoutMs);
    let response: Response;
    try {
      response = await doFetch(`${baseUrl}${path}`, {
        method,
        credentials: "same-origin",
        signal: controller.signal,
        headers: {
          "Content-Type": "application/json",
          "X-CSRF-Protection": "1",
          ...(write ? { "Idempotency-Key": write.key } : {}),
        },
        ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
      });
    } catch {
      throw networkError(timedOut ? "timeout" : "offline");
    } finally {
      clearTimeout(timer);
    }
    const text = await response.text().catch(() => "");
    if (!response.ok) throw errorFromBody(response.status, text);
    try {
      return (text ? JSON.parse(text) : undefined) as T;
    } catch {
      throw new ApiError({
        status: response.status,
        code: "internal",
        message: "The server sent an unreadable answer. Reload the page and try again.",
      });
    }
  }

  const get = <T>(path: string) => request<T>("GET", path);
  const page = (path: string, p: { limit: number; offset: number }) =>
    `${path}?limit=${p.limit}&offset=${p.offset}`;

  return {
    me: () => get("/me"),
    login: (input) => request("POST", "/login", input),
    logout: async () => {
      await request("POST", "/logout", {});
    },

    summary: () => get("/summary"),

    wallets: () => get("/wallets"),
    wallet: (id) => get(`/wallets/${enc(id)}`),
    createWallet: (input, o) => request("POST", "/wallets", input, o),
    updateWallet: (input, o) => request("PUT", `/wallets/${enc(input.id)}`, input, o),
    adjustWallet: (id, input, o) => request("POST", `/wallets/${enc(id)}/adjust`, input, o),

    transactions: (p) => get(page("/transactions", p)),
    transactionPage: (query) => get(`/transactions?${transactionQuery(query)}`),
    transaction: (id) => get(`/transactions/${enc(id)}`),
    createTransaction: (input, o) => request("POST", "/transactions", input, o),
    correctTransaction: (id, input, o) => request("PUT", `/transactions/${enc(id)}`, input, o),
    voidTransaction: (id, input, o) => request("POST", `/transactions/${enc(id)}/void`, input, o),
    history: (id) => get(`/transactions/${enc(id)}/history`),

    categories: () => get("/categories"),
    createCategory: (input, o) => request("POST", "/categories", input, o),
    renameCategory: (id, input, o) => request("PUT", `/categories/${enc(id)}`, input, o),
    archiveCategory: (id, o) => request("POST", `/categories/${enc(id)}/archive`, {}, o),
    unarchiveCategory: (id, o) => request("POST", `/categories/${enc(id)}/unarchive`, {}, o),

    settings: () => get("/settings"),
    updateSettings: (input, o) => request("PUT", "/settings", input, o),

    monthly: (month) => get(`/monthly?month=${enc(month)}`),
    setMonthlyTarget: (month, input, o) =>
      request("PUT", `/monthly/${enc(month)}/target`, input, o),

    schedules: () => get("/schedules"),
    createSchedule: (input, o) => request("POST", "/schedules", input, o),
    updateSchedule: (input, o) => request("PUT", `/schedules/${enc(input.id)}`, input, o),
    schedule: (id) => get(`/schedules/${enc(id)}`),
    dueBills: () => get("/bills/due"),
    bills: (status, p) => get(`${page("/bills", p)}&status=${enc(status)}`),
    upcomingBills: (days) => get(`/bills/upcoming?days=${days}`),
    confirmBill: (id, input, o) => request("POST", `/bills/${enc(id)}/confirm`, input, o),
    skipBill: (id, input, o) => request("POST", `/bills/${enc(id)}/skip`, input, o),

    audit: (p) => get(page("/audit", p)),
  };
}
