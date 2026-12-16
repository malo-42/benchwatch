// The typed client of the benchwatch API. The types come from
// src/schema.d.ts, generated from the OpenAPI document of the API by
// `npm run gen`: a renamed field breaks the build, not the page.

import createClient from "openapi-fetch";
import type { components, paths } from "./schema";

type Schemas = components["schemas"];
export type User = Schemas["User"];
export type Repo = Schemas["Repo"];
export type Benchmark = Schemas["Benchmark"];
export type Point = Schemas["Point"];
export type Run = Schemas["Run"];
export type RunDetail = Schemas["RunDetail"];
export type Comparison = Schemas["Comparison"];
export type ComparisonDetail = Schemas["ComparisonDetail"];
export type Finding = Schemas["Finding"];
export type Progress = Schemas["Progress"];
type ErrorBody = Schemas["Error"];

/** api calls the API of the site that served the page, with its cookie. */
export const api = createClient<paths>({ baseUrl: "", credentials: "same-origin" });

/** ApiError is an error answer of the API, in its single format. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly requestId: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

interface Answer<T> {
  data?: T;
  error?: unknown;
  response: Response;
}

/** unwrap returns the data of a successful answer, or throws an ApiError. */
export async function unwrap<T>(call: Promise<Answer<T>>): Promise<T> {
  const { data, error, response } = await call;
  if (response.ok && data !== undefined) return data;
  const body = (error as Partial<ErrorBody> | undefined)?.error;
  throw new ApiError(
    response.status,
    body?.code ?? "unknown",
    body?.message ?? `${response.status} ${response.statusText}`,
    body?.request_id ?? response.headers.get("X-Request-ID") ?? "",
  );
}

/** me returns the signed-in user, or null when nobody is signed in. */
export async function me(signal?: AbortSignal): Promise<User | null> {
  try {
    return await unwrap(api.GET("/api/me", signal ? { signal } : {}));
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) return null;
    throw err;
  }
}

/** logout ends the session of the signed-in user. */
export async function logout(): Promise<void> {
  const { response } = await api.POST("/api/logout");
  if (!response.ok && response.status !== 401) {
    throw new ApiError(response.status, "unknown", `sign out failed: ${response.status}`, "");
  }
}

/** loginURL is the address that signs in with GitHub, then comes back to next. */
export function loginURL(next: string): string {
  return `/auth/login?next=${encodeURIComponent(next)}`;
}
