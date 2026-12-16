// Pieces of interface shared by the pages.

import { ApiError, loginURL } from "./api";
import { h, type Child } from "./dom";
import { ago, verdictLabel } from "./format";

/** statusPill shows the status of a run. */
export function statusPill(status: string): HTMLElement {
  return h("span", { class: `pill status-${status}` }, status);
}

/** verdictPill shows the verdict of a comparison. */
export function verdictPill(verdict: string): HTMLElement {
  const kind: Record<string, string> = { "~": "same", "?": "unknown" };
  return h("span", { class: `pill verdict-${kind[verdict] ?? verdict}` }, verdictLabel(verdict));
}

/** when shows how long ago date was, with the exact time on hover. */
export function when(date: string | null | undefined): Child {
  if (!date) return "–";
  return h("time", { datetime: date, title: new Date(date).toLocaleString() }, ago(date));
}

/** section is a titled part of a page. */
export function section(title: string, ...children: Child[]): HTMLElement {
  return h("section", {}, h("h2", {}, title), ...children);
}

/** table builds a light table; the numeric columns are aligned right. */
export function table(head: (string | [string, "num"])[], rows: Node[]): HTMLTableElement {
  return h(
    "table",
    {},
    h(
      "thead",
      {},
      h(
        "tr",
        {},
        head.map((c) => (typeof c === "string" ? h("th", { scope: "col" }, c) : h("th", { scope: "col", class: "num" }, c[0]))),
      ),
    ),
    h("tbody", {}, rows),
  );
}

/** empty is the text shown in place of an empty list. */
export function empty(...text: Child[]): HTMLElement {
  return h("p", { class: "empty" }, ...text);
}

interface Pageful<T> {
  items: T[];
  next_cursor?: string | null;
}

/**
 * more returns a "Load more" button that loads the pages after next and
 * hands their items to add. It hides itself on the last page.
 */
export function more<T>(next: string | null | undefined, load: (cursor: string) => Promise<Pageful<T>>, add: (items: T[]) => void): HTMLElement {
  let cursor = next ?? null;
  const button = h("button", { type: "button", class: "secondary" }, "Load more");
  const note = h("span", { class: "muted" });
  const wrap = h("div", { class: "more" }, button, note);
  wrap.hidden = cursor === null;
  button.addEventListener("click", () => {
    if (cursor === null) return;
    button.disabled = true;
    button.textContent = "Loading…";
    note.textContent = "";
    load(cursor)
      .then((page) => {
        add(page.items);
        cursor = page.next_cursor ?? null;
        wrap.hidden = cursor === null;
        button.textContent = "Load more";
      })
      .catch((err: unknown) => {
        button.textContent = "Try again";
        note.textContent = err instanceof Error ? err.message : String(err);
      })
      .finally(() => {
        button.disabled = false;
      });
  });
  return wrap;
}

/** errorView explains an error to the user, with what to do next. */
export function errorView(err: unknown, here: string): HTMLElement {
  if (err instanceof ApiError) {
    switch (err.status) {
      case 401:
        return h(
          "div",
          { class: "notice" },
          h("h1", {}, "Sign in to continue"),
          h("p", {}, "benchwatch shows the repositories you can see on GitHub, once you are signed in."),
          h("a", { class: "button", href: loginURL(here) }, "Sign in with GitHub"),
        );
      case 403:
        return notice("Not allowed", err.message);
      case 404:
        return notice("Not found", err.message, h("a", { href: "/" }, "Back to the repositories"));
      case 429:
        return notice("Too many requests", "Wait a few seconds, then reload the page.");
    }
    return notice(
      "Something went wrong",
      err.message,
      err.requestId && h("p", { class: "muted" }, "Request ID ", h("code", {}, err.requestId), ": the server logs it."),
    );
  }
  if (err instanceof TypeError) {
    return notice("The API cannot be reached", "Check your connection, then reload the page.");
  }
  return notice("Something went wrong", err instanceof Error ? err.message : String(err));
}

function notice(title: string, text: string, ...more: Child[]): HTMLElement {
  return h("div", { class: "notice" }, h("h1", {}, title), h("p", {}, text), ...more);
}
