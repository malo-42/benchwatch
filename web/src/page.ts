// What a page receives from the router.

/** Crumb is a step of the breadcrumb; the last one has no link. */
export interface Crumb {
  label: string;
  href?: string;
}

export interface Page {
  /** app is the element the page draws in. */
  app: HTMLElement;
  /** signal is aborted when the user leaves the page: stop everything. */
  signal: AbortSignal;
  /** query holds the parameters of the address (?package=…). */
  query: URLSearchParams;
  /** hash is the fragment of the address, without #. */
  hash: string;
  /** title sets the title of the tab. */
  title(text: string): void;
  /** crumbs sets the breadcrumb, after the name of the site. */
  crumbs(...steps: Crumb[]): void;
}
