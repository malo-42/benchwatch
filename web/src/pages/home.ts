// The home page: the repositories the user can see.

import { api, type Repo, unwrap } from "../api";
import { h } from "../dom";
import type { Page } from "../page";
import { empty, more, when } from "../view";

const perPage = 30;

export async function homePage(p: Page): Promise<void> {
  const first = await unwrap(api.GET("/api/repos", { params: { query: { limit: perPage } }, signal: p.signal }));
  p.title("Repositories");

  const list = h("ul", { class: "cards" });
  const add = (repos: Repo[]): void => {
    list.append(...repos.map(card));
  };
  add(first.items);

  p.app.replaceChildren(
    h("h1", {}, "Repositories"),
    first.items.length === 0
      ? empty(
          "No repository yet. Install the benchwatch GitHub App on a repository: it shows up here, ",
          "and benchwatch measures its default branch at each push and its pull requests.",
        )
      : list,
    more(
      first.next_cursor,
      (cursor) => unwrap(api.GET("/api/repos", { params: { query: { limit: perPage, cursor } }, signal: p.signal })),
      add,
    ),
  );
}

function card(r: Repo): HTMLElement {
  return h(
    "li",
    {},
    h(
      "a",
      { class: "card", href: `/repos/${r.id}` },
      h("span", { class: "card-title" }, h("span", { class: "muted" }, `${r.owner} / `), r.name),
      h("span", { class: "card-meta" }, h("code", {}, r.default_branch), " · ", r.permission, " · added ", when(r.created_at)),
    ),
  );
}
