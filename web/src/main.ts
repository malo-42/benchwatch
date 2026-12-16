// The dashboard of benchwatch: a single page application with four pages,
// served by the API itself. The router uses the History API, so every
// page has a real address that can be shared.

import "./style.css";
import { ApiError, loginURL, logout, me, type User } from "./api";
import { h, replace } from "./dom";
import type { Crumb, Page } from "./page";
import { benchmarkPage } from "./pages/benchmark";
import { homePage } from "./pages/home";
import { repoPage } from "./pages/repo";
import { runPage } from "./pages/run";
import { errorView } from "./view";

type Handler = (p: Page, ...args: string[]) => Promise<void>;

const routes: [RegExp, Handler][] = [
  [/^\/$/, homePage],
  [/^\/repos\/(\d+)$/, repoPage],
  [/^\/repos\/(\d+)\/benchmarks\/([^/]+)$/, benchmarkPage],
  [/^\/runs\/(\d+)$/, runPage],
];

function element(id: string): HTMLElement {
  const el = document.getElementById(id);
  if (!el) throw new Error(`#${id} is missing from index.html`);
  return el;
}

const app = element("app");
const nav = element("crumbs");
const account = element("account");

let user: User | null | undefined; // undefined: not known yet
let current: AbortController | null = null;
let shown = ""; // path and query of the page on screen

/** here is the address of the page on screen, for the sign in. */
function here(): string {
  return location.pathname + location.search;
}

async function render(): Promise<void> {
  current?.abort();
  const ctrl = new AbortController();
  current = ctrl;
  shown = here();

  const page: Page = {
    app,
    signal: ctrl.signal,
    query: new URLSearchParams(location.search),
    hash: decodeURIComponent(location.hash.slice(1)),
    title: (text) => {
      document.title = text ? `${text} · benchwatch` : "benchwatch";
    },
    crumbs: (...steps) => drawCrumbs(steps),
  };
  page.title("");
  page.crumbs();
  replace(app, h("p", { class: "loading" }, "Loading…"));
  drawAccount();

  try {
    const route = routes.map(([re, fn]) => [re.exec(location.pathname), fn] as const).find(([m]) => m !== null);
    if (!route) throw new ApiError(404, "not_found", "There is no page at this address.", "");
    const [m, fn] = route;
    await fn(page, ...(m?.slice(1) ?? []));
  } catch (err) {
    if (ctrl.signal.aborted) return;
    page.title("Error");
    replace(app, errorView(err, here()));
  }
}

function drawCrumbs(steps: Crumb[]): void {
  replace(
    nav,
    steps.length > 0 &&
      h(
        "ol",
        {},
        steps.map((c, i) =>
          h("li", {}, c.href && i < steps.length - 1 ? h("a", { href: c.href }, c.label) : h("span", { "aria-current": "page" }, c.label)),
        ),
      ),
  );
}

function drawAccount(): void {
  if (user === undefined) return;
  if (user === null) {
    replace(account, h("a", { class: "button small", href: loginURL(here()) }, "Sign in with GitHub"));
    return;
  }
  const out = h("button", { type: "button", class: "link" }, "Sign out");
  out.addEventListener("click", () => {
    out.disabled = true;
    logout()
      .then(() => location.assign("/"))
      .catch(() => {
        out.disabled = false;
      });
  });
  replace(
    account,
    // An avatar that cannot load is left out, rather than shown broken.
    h("img", { class: "avatar", src: user.avatar_url, alt: "", width: 24, height: 24, onerror: (e: Event) => (e.target as Element).remove() }),
    h("span", { class: "login", title: user.name || user.login }, user.login),
    out,
  );
}

/** navigate shows the page at the address to, without reloading. */
export function navigate(to: string): void {
  history.pushState(null, "", to);
  void render();
  window.scrollTo(0, 0);
}

document.addEventListener("click", (e) => {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  const a = e.target instanceof Element ? e.target.closest("a") : null;
  const href = a?.getAttribute("href");
  if (!a || !href || a.hasAttribute("target") || a.hasAttribute("download")) return;
  const url = new URL(href, location.href);
  // The API, the sign in and the other sites are real navigations.
  if (url.origin !== location.origin || /^\/(api|auth|webhooks)\//.test(url.pathname)) return;
  if (url.pathname + url.search === here() && url.hash) return; // an anchor of this page
  e.preventDefault();
  navigate(url.pathname + url.search + url.hash);
});

window.addEventListener("popstate", () => {
  if (here() !== shown) void render();
});

me()
  .then((u) => {
    user = u;
  })
  .catch(() => {
    user = null;
  })
  .finally(drawAccount);

void render();
